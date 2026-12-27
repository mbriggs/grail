package web

import (
	"context"
	"fmt"
	"reflect"
	"slices"
)

// Filters lists controller callbacks in declaration order. Declare
// func (*Products) Filters() web.Filters[*Products] to configure BindActions.
// It runs on a zero controller at startup. Pass request dependencies through
// the controller used to bind actions, never through the declaration receiver.
type Filters[P any] []Filter[P]

type filterSource interface {
	owner() reflect.Type
	bind([]int) []Filter[any]
}

func (Filters[P]) owner() reflect.Type { return reflect.TypeFor[P]() }

func (set Filters[P]) bind(path []int) []Filter[any] {
	receiver := func(controller any) P {
		if len(path) == 0 {
			return controller.(P)
		}
		return reflect.ValueOf(controller).Elem().FieldByIndex(path).Addr().Interface().(P)
	}
	out := make([]Filter[any], len(set))
	for i, f := range set {
		b := Filter[any]{Name: f.Name, Only: f.Only, Except: f.Except, Skip: f.Skip}
		if f.Before != nil {
			b.Before = func(c any, ctx context.Context) (Response, error) { return f.Before(receiver(c), ctx) }
		}
		if f.After != nil {
			b.After = func(c any, ctx context.Context) error { return f.After(receiver(c), ctx) }
		}
		if f.Around != nil {
			b.Around = func(c any, ctx context.Context, next func() error) error { return f.Around(receiver(c), ctx, next) }
		}
		if f.Rescue != nil {
			b.Rescue = func(c any, ctx context.Context, err error) (Response, error) { return f.Rescue(receiver(c), ctx, err) }
		}
		out[i] = b
	}
	return out
}

var standardActions = []string{"Index", "New", "Create", "Show", "Edit", "Update", "Destroy"}

// Use the same single value-embedded lineage as layout lookup. Collect
// declarations at startup without binding any method to a shared instance.
func controllerFilters[C any](actions []string) (map[string][]Filter[any], error) {
	chain, err := controllerChain(reflect.TypeFor[C]())
	if err != nil {
		return nil, err
	}
	if chain == nil {
		return nil, fmt.Errorf("web: %v must embed Controller by value", reflect.TypeFor[C]())
	}
	groups, parents := make([][]Filter[any], len(chain)), make([]filterParent, max(0, len(chain)-1))
	var inherited reflect.Type
	for i := len(chain) - 1; i >= 0; i-- {
		ptr := reflect.PointerTo(chain[i])
		m, ok := ptr.MethodByName("Filters")
		if !ok {
			continue
		}
		// Go promotes methods. An inherited declaration has its original
		// result type, and has already been collected on that ancestor.
		if m.Type.NumIn() != 1 || m.Type.NumOut() != 1 || m.Type.Out(0).Kind() != reflect.Slice || !m.Type.Out(0).Implements(reflect.TypeFor[filterSource]()) {
			return nil, fmt.Errorf("web: invalid Filters declaration on %v", ptr)
		}
		owner := reflect.Zero(m.Type.Out(0)).Interface().(filterSource).owner()
		if owner == inherited {
			continue
		}
		if owner != ptr {
			return nil, fmt.Errorf("web: invalid Filters owner %v on %v", owner, ptr)
		}
		inherited = ptr
		path, pathErr := filterPath(chain[:i+1])
		if pathErr != nil {
			return nil, pathErr
		}
		set := m.Func.Call([]reflect.Value{reflect.New(chain[i])})[0].Interface().(filterSource)
		groups[len(chain)-1-i] = set.bind(path)
		if i != 0 {
			parents[len(chain)-1-i] = filterParent{name: chain[i].String(), acts: func(name string) bool {
				// Only the parent's own BindActions knows its routes. This controller may bind others.
				if routeKeyProblem(name) == "" {
					return true
				}
				m, found := ptr.MethodByName(name)
				return found && actionShaped(m.Type) || slices.Contains(standardActions, name)
			}}
		}
	}
	chains, err := compileFilters(actions, parents, groups...)
	if err != nil { // Name the controller, since a filter often has no name.
		return nil, fmt.Errorf("%w on %v", err, reflect.TypeFor[C]())
	}
	return chains, nil
}

// actionShaped keeps a selector from naming a helper such as Redirect by mistake. An
// action takes a context and at most two IDs, and returns a response or a page's data.
func actionShaped(m reflect.Type) bool {
	if n := m.NumIn(); n < 2 || n > 4 || m.In(1) != reflect.TypeFor[context.Context]() {
		return false
	}
	for i := 2; i < m.NumIn(); i++ {
		if kind := m.In(i).Kind(); kind != reflect.Int64 && kind != reflect.Int32 {
			return false
		}
	}
	return m.NumOut() == 2 && m.Out(1) == reflect.TypeFor[error]()
}

// An alias can give the embedded field a different name from its type.
// A named dependency of that same type must never receive the request.
func filterPath(chain []reflect.Type) ([]int, error) {
	var path []int
	for i, parent := range chain[1:] {
		for field := range chain[i].Fields() {
			if field.Anonymous && field.Type == parent {
				if !field.IsExported() {
					return nil, fmt.Errorf("web: %v can't run the filters of %v, because the embedded field %q isn't exported. Start the type's name with a capital letter", chain[i], parent, field.Name)
				}
				path = append(path, field.Index...)
				break
			}
		}
	}
	return path, nil
}

// Reject a binding typo even if every filter happens to exclude that action.
func bindFiltered[P any](chains map[string][]Filter[any], name string, action controllerAction[P]) controllerAction[P] {
	chain, ok := chains[name]
	if !ok || action == nil {
		panic("web: invalid filter binding for " + name)
	}
	if len(chain) == 0 {
		return action
	}
	rescues, rest := splitRescues(chain)
	inner := func(c any, ctx context.Context) (Response, error) { return action(c.(P), ctx) }
	run := filtered(rest, inner)
	if len(rescues) != 0 {
		run = rescued(rescues, rest, inner)
	}
	return func(c P, ctx context.Context) (Response, error) { return run(c, ctx) }
}
