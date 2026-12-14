package txhooks

import (
	"context"
	"errors"
	"math"
	"slices"
	"testing"
)

type action func(context.Context, any) error

func (a action) Apply(ctx context.Context, root any) error { return a(ctx, root) }

func TestPendingOrderAndSavepoints(t *testing.T) {
	var h Hooks
	closed := errors.New("closed")
	root := New(&h, closed)
	child := h.Child()
	sp := New(&child, closed)
	// These composite keys share a printed representation.
	a := Key{Table: "items", Values: []any{"a b", "c", []byte{1}}}
	b := Key{Table: "items", Values: []any{"a", "b c", []byte{1}}}
	c := Key{Table: "other", Values: b.Values}
	var calls []string
	set := func(s Scope, k Key, name string) {
		t.Helper()
		if err := Set(s, k, action(func(ctx context.Context, tx any) error {
			if tx != &h {
				t.Fatal("flushed on savepoint")
			}
			calls = append(calls, name)
			return nil
		})); err != nil {
			t.Fatal(err)
		}
	}
	zero := Key{Table: "items", Values: []any{0.0}}
	set(root, zero, "zero")
	set(sp, Key{Table: "items", Values: []any{math.Copysign(0, -1)}}, "zero replaced")
	set(root, a, "replaced")
	set(root, b, "b")
	set(root, c, "suppressed")
	if Lookup(sp, a) == nil {
		t.Fatal("parent work invisible")
	}
	set(sp, a, "a")
	if err := Set(sp, c, nil); err != nil {
		t.Fatal(err)
	}
	if Lookup(sp, c) != nil || Lookup(root, c) == nil {
		t.Fatal("cancellation leaked")
	}
	if err := child.Flush(t.Context(), &child); err != nil {
		t.Fatal(err)
	}
	child.Commit()
	if err := Set(sp, a, nil); !errors.Is(err, closed) {
		t.Fatal(err)
	}
	undo := h.Child()
	set(New(&undo, closed), a, "rolled back")
	undo.Rollback()
	if err := h.Flush(t.Context(), &h); err != nil {
		t.Fatal(err)
	}
	h.Commit()
	if !slices.Equal(calls, []string{"zero replaced", "a", "b"}) || Lookup(root, a) != nil {
		t.Fatal(calls)
	}
}
