package testcases

import "testing"

// PanicsAs rejects a missing panic and unrelated runtime panics.
func PanicsAs[T error](t testing.TB, operation func()) {
	t.Helper()
	defer func() {
		got := recover()
		if _, ok := got.(T); !ok {
			t.Fatalf("expected panic of type %T, got %T", *new(T), got)
		}
	}()
	operation()
}
