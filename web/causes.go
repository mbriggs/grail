package web

import (
	"context"
	"database/sql"
	"io"
	"io/fs"
	"net"
	"os"
	"reflect"
	"slices"
	"strings"

	"github.com/mbriggs/grail/internal/deverror"
	"github.com/mbriggs/grail/internal/errtree"
)

// maxCauses bounds a list that a custom Unwrap method could make endless.
const maxCauses = 32

// maxCauseSteps also counts the wrappers that the list leaves out.
const maxCauseSteps = 8 * maxCauses

// sentinels are the standard errors that apps check for most.
var sentinels = []struct {
	err       error
	pkg, name string
}{
	{sql.ErrNoRows, "database/sql", "sql.ErrNoRows"},
	{sql.ErrTxDone, "database/sql", "sql.ErrTxDone"},
	{sql.ErrConnDone, "database/sql", "sql.ErrConnDone"},
	{context.Canceled, "context", "context.Canceled"},
	{context.DeadlineExceeded, "context", "context.DeadlineExceeded"},
	{os.ErrDeadlineExceeded, "os", "os.ErrDeadlineExceeded"},
	{fs.ErrNotExist, "io/fs", "fs.ErrNotExist"},
	{fs.ErrExist, "io/fs", "fs.ErrExist"},
	{fs.ErrPermission, "io/fs", "fs.ErrPermission"},
	{io.EOF, "io", "io.EOF"},
	{io.ErrUnexpectedEOF, "io", "io.ErrUnexpectedEOF"},
	{net.ErrClosed, "net", "net.ErrClosed"},
}

// causeWalk lists the errors inside another for the development server, from
// the outside in. It follows the same edges as errors.Is.
type causeWalk struct {
	found []deverror.Cause
	path  []error // The pointers above this one, to stop at a cycle.
	steps int
	more  bool
}

// causeSpot is where the walk has got to.
type causeSpot struct {
	depth, branch int
	outer         int // The index in found of the nearest listed error around it, or -1.
	at            int // Where its text starts in the whole message, or -1.
}

func causesOf(err error) ([]deverror.Cause, bool) {
	walk := causeWalk{steps: maxCauseSteps}
	walk.visit(err, causeSpot{outer: -1})
	return walk.found, walk.more
}

func (c *causeWalk) visit(err error, here causeSpot) {
	if err == nil {
		return
	}
	if len(c.found) >= maxCauses || c.steps <= 0 || c.above(err) {
		c.cut(here.outer)
		return
	}
	c.steps--
	if reflect.TypeOf(err).Kind() == reflect.Pointer {
		c.path = append(c.path, err)
		defer func() { c.path = c.path[:len(c.path)-1] }()
	}
	inner := unwrapped(err)
	// An error that only leads back to itself keeps its own text.
	loops := len(inner) == 1 && c.above(inner[0])
	if loops {
		inner = nil
	}
	text, starts := ownText(err, inner)
	cause := describe(err, text)
	cause.Branch, cause.Depth, cause.At = here.branch, here.depth, here.at
	if len(inner) > 1 {
		cause.Joined = len(inner)
	}
	// These two add nothing without text. Any other type might mean something.
	bare := text == "" && len(inner) == 1 && (cause.Type == "*fmt.wrapError" || cause.Type == "*errors.joinError")
	if !bare || c.steps == 0 {
		here.branch, here.outer = 0, len(c.found)
		c.found = append(c.found, cause)
	}
	if loops {
		c.cut(here.outer)
	}
	c.visitInner(inner, starts, here)
}

func (c *causeWalk) visitInner(inner []error, starts []int, outer causeSpot) {
	for i, e := range inner {
		if len(c.found) >= maxCauses {
			c.cut(outer.outer)
			return
		}
		next := outer
		if next.at = -1; outer.at >= 0 && starts[i] >= 0 {
			next.at = outer.at + starts[i]
		}
		if len(inner) > 1 {
			next.depth, next.branch = outer.depth+1, i+1
		}
		c.visit(e, next)
	}
}

// above reports whether the walk is already inside err.
func (c *causeWalk) above(err error) bool {
	return reflect.TypeOf(err).Kind() == reflect.Pointer && slices.Contains(c.path, err)
}

// cut records that the list leaves out something inside a listed error.
func (c *causeWalk) cut(outer int) {
	c.more = true
	if outer >= 0 {
		c.found[outer].Cut = true
	}
}

func describe(err error, text string) deverror.Cause {
	kind := reflect.TypeOf(err)
	cause := deverror.Cause{Message: text, Type: kind.String()}
	cause.Name, cause.NamePackage = sentinel(err)
	if kind.Kind() == reflect.Pointer {
		kind = kind.Elem()
	}
	cause.Package = kind.PkgPath()
	//nolint:errorlint // Look at this error alone.
	if _, ok := err.(*errtree.RollbackError); ok {
		// Apps know it by its public name.
		cause.Type, cause.Package = "*record.RollbackError", "github.com/mbriggs/grail/record"
	}
	return cause
}

// ownText is what an error adds to the text of the ones inside it, and where
// each of those starts in its whole text. A start is -1 if that isn't clear.
func ownText(err error, inner []error) (own string, starts []int) {
	text := errorText(err)
	starts = slices.Repeat([]int{-1}, len(inner))
	if len(inner) == 0 {
		return text, starts
	}
	if len(inner) > maxCauses {
		// Most of these aren't listed, so don't ask each one for its text.
		if reflect.TypeOf(err).String() == "*errors.joinError" {
			return "", starts
		}
		return text, starts
	}
	texts := make([]string, 0, len(inner))
	for _, e := range inner {
		texts = append(texts, errorText(e))
	}
	all := strings.Join(texts, "\n")
	if text == all {
		at := 0
		for i, t := range texts {
			starts[i], at = at, at+len(t)+1
		}
		return "", starts
	}
	if own, ok := strings.CutSuffix(text, ": "+all); ok && len(inner) == 1 {
		starts[0] = len(own) + 2
		return own, starts
	}
	for i, t := range texts {
		if t != "" && strings.Count(text, t) == 1 {
			starts[i] = strings.Index(text, t)
		}
	}
	return text, starts
}

// guarded runs an error's own method, or returns other if it panics. A page
// about one failure must not cause another.
func guarded[T any](call func() T, other T) (result T) {
	defer func() {
		if recover() != nil {
			result = other
		}
	}()
	return call()
}

func errorText(err error) string { return guarded(err.Error, "[its Error method panicked]") }

func unwrapped(err error) []error {
	var inner []error
	//nolint:errorlint // Take one step at a time, as errors.Is does.
	switch e := err.(type) {
	case interface{ Unwrap() error }:
		inner = []error{guarded(e.Unwrap, nil)}
	case interface{ Unwrap() []error }:
		inner = slices.Clone(guarded(e.Unwrap, nil))
	}
	return slices.DeleteFunc(inner, func(e error) bool { return e == nil })
}

// sentinel finds a standard error that errors.Is reports for this one
// alone, either by identity or through its own Is method.
func sentinel(err error) (name, pkg string) {
	//nolint:errorlint // The errors inside this one get their own entries.
	custom, ok := err.(interface{ Is(error) bool })
	for _, s := range sentinels {
		if errtree.Exact(err, s.err) || ok && guarded(func() bool { return custom.Is(s.err) }, false) {
			return s.name, s.pkg
		}
	}
	return "", ""
}
