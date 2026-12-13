package record

import (
	"slices"

	"grail/arel"
)

// Writable ties the value, row and writable column together.
type Writable[T, V any] interface {
	arel.Target[T]
	Set(V) arel.Assignment[T]
}

type Change[V any] struct {
	Before, After V
	changed       bool
}

func (c Change[V]) Changed() bool { return c.changed }

// Changes is a mutable patch against a loaded row. An omitted field is untouched.
// Use Diff to retain a snapshot. Keep reference-backed column values immutable.
type Changes[T any] struct{ fields []pending[T] }

type pending[T any] struct {
	assignment arel.Assignment[T]
	change     any
}

func (c Changes[T]) Any() bool { return len(c.fields) != 0 }

// Diff snapshots the proposed changes. A successful write can return
// different values, including timestamps and database-generated columns.
func (c Changes[T]) Diff() Diff[T] {
	var d Diff[T]
	for _, f := range c.fields {
		d.fields = append(d.fields, difference{f.assignment.Name(), f.change})
	}
	return d
}

// Clear drops selected proposals, or the entire patch when called without columns.
func (c *Changes[T]) Clear(columns ...arel.Target[T]) {
	if len(columns) == 0 {
		c.fields = nil
		return
	}
	for _, col := range columns {
		if i := c.index(arel.Name(col)); i >= 0 {
			c.fields = slices.Delete(c.fields, i, i+1)
		}
	}
}

func (c Changes[T]) Changed(column arel.Target[T]) bool { return c.index(arel.Name(column)) >= 0 }
func (c Changes[T]) index(name string) int {
	for i, f := range c.fields {
		if f.assignment.Name() == name {
			return i
		}
	}
	return -1
}
func (c Changes[T]) Assignments() []arel.Assignment[T] {
	if !c.Any() {
		return nil
	}
	out := make([]arel.Assignment[T], len(c.fields))
	for i, f := range c.fields {
		out[i] = f.assignment
	}
	return out
}

func track[T, V any](c *Changes[T], a arel.Assignment[T], delta Change[V]) {
	i := c.index(a.Name())
	if !delta.changed {
		if i >= 0 {
			c.fields = slices.Delete(c.fields, i, i+1)
		}
		return
	}
	f := pending[T]{a, delta}
	if i < 0 {
		c.fields = append(c.fields, f)
	} else {
		c.fields[i] = f
	}
}

// Set compares a proposal to the original value. Reverting removes the assignment.
func Set[T, V any](c *Changes[T], field Writable[T, V], before, after V) Change[V] {
	return SetFunc(c, field, before, after, sameValue[V])
}

// SetFunc chooses application-specific equality, such as semantic JSON equality.
// Treat both inputs as immutable for the lifetime of the change.
func SetFunc[T, V any](c *Changes[T], field Writable[T, V], before, after V, same func(V, V) bool) Change[V] {
	d := Change[V]{before, after, !same(before, after)}
	track(c, field.Set(after), d)
	return d
}

type Nullable[T, V any] interface {
	Writable[T, V]
	Null() arel.Assignment[T]
}

// SetNullable compares pointed-to values. A nil proposal explicitly sets SQL NULL.
func SetNullable[T, V any](c *Changes[T], field Nullable[T, V], before, after *V) Change[*V] {
	return SetNullableFunc(c, field, before, after, sameValue[V])
}

func SetNullableFunc[T, V any](c *Changes[T], field Nullable[T, V], before, after *V, same func(V, V) bool) Change[*V] {
	changed := (before == nil) != (after == nil) || before != nil && after != nil && !same(*before, *after)
	assignment := field.Null()
	if after != nil {
		assignment = field.Set(*after)
	}
	d := Change[*V]{before, after, changed}
	track(c, assignment, d)
	return d
}
