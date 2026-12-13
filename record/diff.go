package record

import (
	"reflect"
	"time"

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

type Nullable[T, V any] interface {
	Writable[T, V]
	Null() arel.Assignment[T]
}

// Diff describes differences between two row values. It includes
// database-owned columns and cannot be submitted as an update.
// Keep reference-backed column values immutable while using the result.
type Diff[T any] struct {
	fields []difference
}

type difference struct {
	name   string
	change any // Change[V] or Change[*V] for the generated column
}

func (d Diff[T]) Any() bool { return len(d.fields) > 0 }

// Names returns changed column names in comparison order.
func (d Diff[T]) Names() []string {
	names := make([]string, len(d.fields))
	for i, f := range d.fields {
		names[i] = f.name
	}
	return names
}

func (d Diff[T]) Changed(column arel.Target[T]) bool { return d.lookup(column) != nil }

func (d Diff[T]) lookup(column arel.Target[T]) any {
	name := arel.Name(column)
	for _, f := range d.fields {
		if f.name == name {
			return f.change
		}
	}
	return nil
}

// ChangeFor retrieves a non-nullable column's before and after values.
// An unchanged column returns the zero Change.
func ChangeFor[T, V any](d Diff[T], field Writable[T, V]) Change[V] {
	change, _ := d.lookup(field).(Change[V])
	return change
}

// NullableChangeFor distinguishes SQL NULL from the column's zero value.
func NullableChangeFor[T, V any](d Diff[T], field Nullable[T, V]) Change[*V] {
	change, _ := d.lookup(field).(Change[*V])
	return change
}

// Compare adds a single non-nullable column to a generated comparison.
// Compare each column once, in schema order.
func Compare[T, V any](d *Diff[T], field Writable[T, V], before, after V) {
	if !sameValue(before, after) {
		d.fields = append(d.fields, difference{arel.Name(field), Change[V]{before, after, true}})
	}
}

// CompareNullable compares the values behind nullable column pointers.
func CompareNullable[T, V any](d *Diff[T], field Nullable[T, V], before, after *V) {
	if (before == nil) != (after == nil) || before != nil && !sameValue(*before, *after) {
		d.fields = append(d.fields, difference{arel.Name(field), Change[*V]{before, after, true}})
	}
}

// Compare Go representations, including slice contents and numeric
// coefficients. SQL equality can differ (for example, a NOCASE collation).
func sameValue[V any](a, b V) bool {
	if instant, ok := any(a).(time.Time); ok {
		other, ok := any(b).(time.Time)
		return ok && instant.Equal(other)
	}
	return reflect.DeepEqual(a, b)
}
