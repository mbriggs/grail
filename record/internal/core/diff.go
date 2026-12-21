package core

import (
	"cmp"
	"slices"
	"time"

	"github.com/mbriggs/grail/arel"
	"github.com/mbriggs/grail/internal/sqlcore"
)

// Writable ties the value, row and writable column together.
type Writable[T, V any] interface {
	arel.Target[*T]
	Set(V) arel.Assignment[*T]
}

type Nullable[T, V any] interface {
	Writable[T, V]
	Null() arel.Assignment[*T]
}

// Diff describes differences between two row values. It includes
// database-owned columns and cannot be submitted as an update.
// Only the changed names are retained, in schema order.
type Diff[T any] struct {
	fields []string
}

func (d Diff[T]) Any() bool { return len(d.fields) > 0 }

// Names returns an independent list in schema order, including an empty list for an unchanged row.
func (d Diff[T]) Names() []string { return append([]string{}, d.fields...) }

func (d Diff[T]) Changed(column arel.Target[*T]) bool {
	return slices.Contains(d.fields, sqlcore.Name(column))
}

type timeField[T, V any] struct {
	Nullable[T, V]
	equal func(time.Time, time.Time) bool
}

func (f timeField[T, V]) timeComparison() func(time.Time, time.Time) bool { return f.equal }

func timeComparison(field any) func(time.Time, time.Time) bool {
	if f, ok := field.(interface {
		timeComparison() func(time.Time, time.Time) bool
	}); ok {
		return f.timeComparison()
	}
	return time.Time.Equal
}

// DateField marks a generated DATE or DATE[] comparison. Only the calendar
// day in each value's own location participates in equality.
func DateField[T any, V time.Time | []time.Time](field Nullable[T, V]) Nullable[T, V] {
	return timeField[T, V]{field, SameDay}
}

// WallTimeField marks generated PostgreSQL timestamp without time zone
// comparisons. Like pgx, compare the displayed date and clock in each location.
func WallTimeField[T any, V time.Time | []time.Time](field Nullable[T, V]) Nullable[T, V] {
	return timeField[T, V]{field, SameWallTime}
}

func SameWallTime(a, b time.Time) bool {
	ah, am, as := a.Clock()
	bh, bm, bs := b.Clock()
	return SameDay(a, b) && ah == bh && am == bm && as == bs && a.Nanosecond() == b.Nanosecond()
}

func SameDay(a, b time.Time) bool {
	y, m, d := a.Date()
	yy, mm, dd := b.Date()
	return y == yy && m == mm && d == dd
}

// Compare adds a single non-nullable column to a generated comparison.
// Compare each column once, in schema order.
func Compare[T, V any](native func(any, any) bool, d *Diff[T], field Writable[T, V], before, after V) {
	if !sameValue(native, field, before, after) {
		d.fields = append(d.fields, sqlcore.Name(field))
	}
}

// CompareNullable compares the values behind nullable column pointers.
func CompareNullable[T, V any](native func(any, any) bool, d *Diff[T], field Nullable[T, V], before, after *V) {
	if !sameNullable(native, field, before, after) {
		d.fields = append(d.fields, sqlcore.Name(field))
	}
}

func sameNullable[V any](native func(any, any) bool, field any, a, b *V) bool {
	if a == nil || b == nil {
		return a == b
	}
	return sameValue(native, field, *a, *b)
}

// AppendChange adds a generated assignment when the value differs or the
// column requires an explicit value on insert, even for a Go zero value.
func AppendChange[T, V any](native func(any, any) bool, fields *[]arel.Assignment[*T], field Writable[T, V], before, after V, required bool) {
	if required || !sameValue(native, field, before, after) {
		*fields = append(*fields, field.Set(after))
	}
}

// AppendNullableChange preserves SQL NULL independently of the Go zero value.
func AppendNullableChange[T, V any](native func(any, any) bool, fields *[]arel.Assignment[*T], field Nullable[T, V], before, after *V) {
	if sameNullable(native, field, before, after) {
		return
	}
	if after == nil {
		*fields = append(*fields, field.Null())
		return
	}
	*fields = append(*fields, field.Set(*after))
}

// Compare instants unless the column stores a date or a local clock.
// SQL equality can still differ (for example, a NOCASE collation).
func sameValue[V any](native func(any, any) bool, field any, a, b V) bool {
	switch x := any(a).(type) {
	case string, bool, int, int16, int32, int64, uint32:
		return any(a) == any(b)
	case time.Time:
		other, ok := any(b).(time.Time)
		return ok && timeComparison(field)(x, other)
	case float32:
		y, ok := any(b).(float32)
		return ok && SameFloat(x, y)
	case float64:
		y, ok := any(b).(float64)
		return ok && SameFloat(x, y)
	case []time.Time:
		return SameSlice(x, b, timeComparison(field))
	case []float32:
		return SameSlice(x, b, SameFloat[float32])
	case []float64:
		return SameSlice(x, b, SameFloat[float64])
	default:
		return native(a, b)
	}
}

func SameFloat[F float32 | float64](a, b F) bool { return cmp.Compare(a, b) == 0 }

func SameSlice[E any](a []E, other any, equal func(E, E) bool) bool {
	b, ok := other.([]E)
	return ok && (a == nil) == (b == nil) && slices.EqualFunc(a, b, equal)
}
