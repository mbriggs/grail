// Package assert checks invariants over engine-owned state.
package assert

import "reflect"

// Violation identifies a framework bug. Msg must not contain request data.
type Violation struct{ Msg string }

func (v Violation) Error() string { return v.Msg }

// Rethrow propagates invariant failures across callback recovery boundaries.
func Rethrow(v any) {
	switch v.(type) {
	case Violation, *Violation:
		panic(v)
	}
}

func That(cond bool, msg string) {
	if !cond {
		panic(Violation{Msg: msg})
	}
}

// NotNil also rejects a typed nil inside an interface.
func NotNil(v any, msg string) {
	value := reflect.ValueOf(v)
	switch value.Kind() { //nolint:exhaustive // IsNil is defined only for these kinds.
	case reflect.Chan, reflect.Func, reflect.Interface, reflect.Map, reflect.Pointer, reflect.Slice, reflect.UnsafePointer:
		That(!value.IsNil(), msg)
	default:
		That(value.IsValid(), msg)
	}
}

func Equal[T comparable](got, want T, msg string) {
	That(got == want, msg)
}
