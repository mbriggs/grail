package web

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"slices"
	"sync/atomic"
)

// Filter declares one Before, After, Around or Rescue callback, or a Skip of a
// previously named callback. Use method expressions on the request controller.
// Only and Except select action names at registration. Omit both for all. A name must
// be an action bound with this controller. A filter inherited from a parent can also
// name a standard action or a method of that parent, which does nothing in a child
// that doesn't bind it.
//
// Before returns (nil, nil) to continue, a response to halt, or an error.
// After runs on successful action and render, before HTTP publication.
// Around calls next exactly once, synchronously, and can return an error. It can also
// return one instead of calling next, as when a transaction does not begin.
// Ordinary Go defers unwind on halts, errors and panics.
//
// Rescue answers an error from the action or a filter before it, in place of the
// usual error page. Return a response, or the same error to pass it on. Wherever it
// is listed, it runs after every Around has finished, so a transaction there has
// rolled back. The last one declared runs first, so a child controller answers
// before its parent. Headers and cookies set so far are gone. It never sees a
// panic, a canceled request, a failed rollback, another failure with several
// causes, or anything that fails once the action has succeeded or a Before has
// answered, such as the page.
type Filter[P any] struct {
	Before       func(P, context.Context) (Response, error)
	After        func(P, context.Context) error
	Around       func(P, context.Context, func() error) error
	Rescue       func(P, context.Context, error) (Response, error)
	Name         string
	Skip         string
	Only, Except []string
}

// Bind selectors once, in declaration order, before serving any requests.
// Child declarations append to the inherited chain. A skip can only remove
// a previously registered check, never replace one by naming it again.
//
// The last group belongs to the controller being bound, so it can select only actions
// bound here. An inherited one can also name an action that this child leaves out.
// parents describes, for each earlier group, the controller that it comes from.
func compileFilters[P any](actions []string, parents []filterParent, groups ...[]Filter[P]) (map[string][]Filter[P], error) {
	chains := make(map[string][]Filter[P], len(actions))
	for _, name := range actions {
		if _, exists := chains[name]; exists || name == "" {
			return nil, fmt.Errorf("web: invalid or duplicate action %q", name)
		}
		chains[name] = nil
	}
	seen := make(map[string]int)
	for i, group := range groups {
		known := func(name string) bool {
			return slices.Contains(actions, name) || i < len(parents) && parents[i].acts != nil && parents[i].acts(name)
		}
		for _, f := range group {
			if err := f.validate(known); err != nil {
				return nil, err
			}
			if err := f.checkName(seen, i, parents); err != nil {
				return nil, err
			}
			if f.Name != "" {
				seen[f.Name] = i
			}
			for name, chain := range chains {
				if f.Only != nil && !slices.Contains(f.Only, name) || slices.Contains(f.Except, name) {
					continue
				}
				if f.Skip != "" {
					chains[name] = slices.DeleteFunc(chain, func(old Filter[P]) bool { return old.Name == f.Skip })
				} else {
					chains[name] = append(chain, f)
				}
			}
		}
	}
	return chains, nil
}

// checkName compares a filter with the earlier ones, whose groups seen holds by name.
func (f Filter[P]) checkName(seen map[string]int, group int, parents []filterParent) error {
	if at, taken := seen[f.Name]; taken && at < group && at < len(parents) {
		return fmt.Errorf("web: filter %q already comes from %s, whose filters also run", f.Name, parents[at].name)
	} else if taken {
		return fmt.Errorf("web: two filters are named %q", f.Name)
	}
	if _, ok := seen[f.Skip]; f.Skip != "" && !ok {
		return fmt.Errorf("web: can't skip %q, because no earlier filter has that name", f.Skip)
	}
	return nil
}

// filterParent is a controller whose filters a child inherits.
type filterParent struct {
	name string
	acts func(string) bool // Reports whether a name is one of its actions.
}

func (f Filter[P]) validate(known func(string) bool) error {
	n := 0
	for _, set := range []bool{f.Before != nil, f.After != nil, f.Around != nil, f.Rescue != nil, f.Skip != ""} {
		if set {
			n++
		}
	}
	if n != 1 {
		return fmt.Errorf("web: filter %q needs exactly one of Before, After, Around, Rescue and Skip", f.Name)
	}
	if f.Skip != "" && f.Name != "" {
		return fmt.Errorf("web: filter %q can't have a name and skip %q", f.Name, f.Skip)
	}
	if f.Only != nil && f.Except != nil {
		return fmt.Errorf("web: conflicting selectors for %q", f.Name)
	}
	for _, names := range [][]string{f.Only, f.Except} {
		if names != nil && len(names) == 0 {
			return fmt.Errorf("web: empty selector for %q", f.Name)
		}
		for _, name := range names {
			if !known(name) {
				return fmt.Errorf("web: filter %q selects unknown action %q", f.Name, name)
			}
		}
	}
	return nil
}

type controllerAction[P any] func(P, context.Context) (Response, error)

func filterContext(c any, ctx context.Context) context.Context {
	if owner, ok := c.(controller); ok {
		if r := owner.currentRequest(); r != nil {
			return r.Context()
		}
	}
	return ctx
}

// Leading before filters can return the action's original Response.
// Allocate request-local state only for callbacks that span rendering.
func filtered[P any](chain []Filter[P], action controllerAction[P]) controllerAction[P] {
	if len(chain) == 0 {
		return action
	}
	if before := chain[0].Before; before != nil {
		next := filtered(chain[1:], action)
		return func(c P, ctx context.Context) (Response, error) {
			response, err := before(c, ctx)
			if err != nil || response != nil {
				return response, err
			}
			ctx = filterContext(c, ctx)
			if err := ctx.Err(); err != nil {
				return nil, err
			}
			return next(c, ctx)
		}
	}
	return func(c P, ctx context.Context) (Response, error) {
		return func(w http.ResponseWriter) error {
			call := filterCall[P]{controller: c, w: w, chain: chain, action: action}
			return call.run(ctx)
		}, nil
	}
}

type filterCall[P any] struct {
	controller P
	w          http.ResponseWriter
	action     controllerAction[P]
	chain      []Filter[P]
	completed  bool
}

func (call *filterCall[P]) run(parent context.Context) error {
	c, ctx := call.controller, filterContext(call.controller, parent)
	if err := ctx.Err(); err != nil {
		return err
	}
	if len(call.chain) == 0 {
		response, err := call.action(c, ctx)
		if err != nil {
			return err
		}
		err = stage(ctx, call.w, response)
		call.completed = err == nil
		return err
	}
	f := call.chain[0]
	call.chain = call.chain[1:]
	switch {
	case f.Before != nil:
		response, err := f.Before(c, ctx)
		if err != nil {
			return err
		}
		if response != nil {
			return stage(ctx, call.w, response)
		}
		return call.run(parent)
	case f.After != nil:
		// A before filter can successfully render without running the action.
		if err := call.run(parent); err != nil || !call.completed {
			return err
		}
		return f.After(c, filterContext(c, ctx))
	default:
		return runAround(func(next func() error) error { return f.Around(c, ctx, next) }, func() error {
			return call.run(parent)
		})
	}
}

var errFilterNext = errors.New("web: around filter must call next once before returning")

// A hook cannot accidentally commit after swallowing a failure, recovering
// a panic, or returning while another goroutine is still rendering.
func runAround(around func(func() error) error, next func() error) (err error) {
	var used, repeated atomic.Bool
	done := make(chan struct{})
	var failure error
	defer func() {
		if used.Swap(true) {
			select {
			case <-done:
			default:
				repeated.Store(true)
				<-done
			}
		} else if err == nil {
			repeated.Store(true)
		}
		if repeated.Load() {
			err = errors.Join(errFilterNext, err)
		}
		if failure != nil && !errors.Is(err, failure) {
			if err == nil {
				err = failure
			} else {
				err = errors.Join(failure, err)
			}
		}
	}()
	return around(func() error {
		if !used.CompareAndSwap(false, true) {
			repeated.Store(true)
			return errFilterNext
		}
		defer close(done)
		failure = errFilterNext
		failure = next()
		return failure
	})
}
