package errtree

import (
	"reflect"
	"slices"
)

// Identities returns the pointer errors in a bounded walk of err and the
// length of the prefix before the first fork.
// Go errors can be non-comparable values or shared sentinels. Only pointer
// errors have stable object identity. Bound traversal of custom Unwrap graphs.
func Identities(err error) (objects []error, chain int) {
	objects, chain, _ = Inspect(err)
	return
}

// Inspect also reports whether the bounded traversal visited every cause.
func Inspect(err error) (objects []error, chain int, complete bool) {
	return walk(err, func(error) {})
}

// Each visits the same bounded walk, with errors that are values too.
func Each(err error, visit func(error)) { walk(err, visit) }

func walk(err error, visit func(error)) (objects []error, chain int, complete bool) {
	pending := []error{err}
	truncated := false
	linear := true
	for budget := 64; budget > 0 && len(pending) > 0; budget-- {
		n := len(pending) - 1
		e := pending[n]
		pending = pending[:n]
		if e == nil {
			continue
		}
		if reflect.ValueOf(e).Kind() == reflect.Pointer {
			if slices.Contains(objects, e) {
				continue
			}
			objects = append(objects, e)
			if linear {
				chain++
			}
		}
		visit(e)
		//nolint:errorlint // Walk exactly one edge to preserve the branch and depth limits.
		switch u := e.(type) {
		case interface{ Unwrap() error }:
			if child := u.Unwrap(); child != nil {
				pending = append(pending, child)
			}
		case interface{ Unwrap() []error }:
			children := u.Unwrap()
			if len(children) > 1 {
				linear = false
			}
			if len(children) > budget {
				truncated = true
			}
			pending = append(pending, children[:min(len(children), budget)]...)
		}
	}
	return objects, chain, !truncated && len(pending) == 0
}
