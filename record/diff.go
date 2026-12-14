package record

import (
	"cmp"
	"reflect"
	"slices"
	"time"

	"github.com/jackc/pgx/v5/pgtype"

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

// ChangeFor retrieves a value field's before and after values, including
// nullable PostgreSQL multiranges.
// An unchanged column returns the zero Change.
func ChangeFor[T, V any](d Diff[T], field Writable[T, V]) Change[V] {
	change, _ := d.lookup(field).(Change[V])
	return change
}

// NullableChangeFor retrieves a pointer field's before and after values.
func NullableChangeFor[T, V any](d Diff[T], field Nullable[T, V]) Change[*V] {
	change, _ := d.lookup(field).(Change[*V])
	return change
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
// day in each value's own location participates in equality. The change
// still retains the caller's original time values.
func DateField[T any, V time.Time | []time.Time](field Nullable[T, V]) Nullable[T, V] {
	return timeField[T, V]{field, sameDay}
}

// WallTimeField marks generated PostgreSQL timestamp without time zone
// comparisons. Like pgx, compare the displayed date and clock in each location.
func WallTimeField[T any, V time.Time | []time.Time](field Nullable[T, V]) Nullable[T, V] {
	return timeField[T, V]{field, sameWallTime}
}

func sameWallTime(a, b time.Time) bool {
	ah, am, as := a.Clock()
	bh, bm, bs := b.Clock()
	return sameDay(a, b) && ah == bh && am == bm && as == bs && a.Nanosecond() == b.Nanosecond()
}

func sameDay(a, b time.Time) bool {
	y, m, d := a.Date()
	yy, mm, dd := b.Date()
	return y == yy && m == mm && d == dd
}

// Compare adds a single non-nullable column to a generated comparison.
// Compare each column once, in schema order.
func Compare[T, V any](d *Diff[T], field Writable[T, V], before, after V) {
	if !sameValue(field, before, after) {
		d.fields = append(d.fields, difference{arel.Name(field), Change[V]{before, after, true}})
	}
}

// CompareNullable compares the values behind nullable column pointers.
func CompareNullable[T, V any](d *Diff[T], field Nullable[T, V], before, after *V) {
	if !sameNullable(field, before, after) {
		d.fields = append(d.fields, difference{arel.Name(field), Change[*V]{before, after, true}})
	}
}

func sameNullable[V any](field any, a, b *V) bool {
	if a == nil || b == nil {
		return a == b
	}
	return sameValue(field, *a, *b)
}

// AppendChange adds a generated assignment when the value differs or the
// column requires an explicit value on insert, even for a Go zero value.
func AppendChange[T, V any](fields *Row[T], field Writable[T, V], before, after V, required bool) {
	if required || !sameValue(field, before, after) {
		*fields = append(*fields, field.Set(after))
	}
}

// AppendNullableChange preserves SQL NULL independently of the Go zero value.
func AppendNullableChange[T, V any](fields *Row[T], field Nullable[T, V], before, after *V) {
	if sameNullable(field, before, after) {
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
func sameValue[V any](field any, a, b V) bool {
	switch x := any(a).(type) {
	case string, bool, int, int16, int32, int64, uint32:
		return any(a) == any(b)
	case time.Time:
		other, ok := any(b).(time.Time)
		return ok && timeComparison(field)(x, other)
	case float32:
		y, ok := any(b).(float32)
		return ok && sameFloat(x, y)
	case float64:
		y, ok := any(b).(float64)
		return ok && sameFloat(x, y)
	case []time.Time:
		return sameSlice(x, b, timeComparison(field))
	case []float32:
		return sameSlice(x, b, sameFloat[float32])
	case []float64:
		return sameSlice(x, b, sameFloat[float64])
	default:
		return sameNative(a, b)
	}
}

func sameNative(a, b any) bool {
	switch a.(type) {
	case pgtype.Bits, []pgtype.Bits:
		return sameColumn(a, b, sameBits)
	case pgtype.Numeric, []pgtype.Numeric:
		return sameColumn(a, b, sameDecimal)
	case pgtype.Range[pgtype.Numeric], []pgtype.Range[pgtype.Numeric],
		multiRange[pgtype.Numeric], []multiRange[pgtype.Numeric]:
		return sameRangeColumn(a, b, sameDecimal)
	case pgtype.Range[pgtype.Date], []pgtype.Range[pgtype.Date],
		multiRange[pgtype.Date], []multiRange[pgtype.Date]:
		return sameRangeColumn(a, b, temporalBound[pgtype.Date](sameDay))
	case pgtype.Range[pgtype.Timestamp], []pgtype.Range[pgtype.Timestamp],
		multiRange[pgtype.Timestamp], []multiRange[pgtype.Timestamp]:
		return sameRangeColumn(a, b, temporalBound[pgtype.Timestamp](sameWallTime))
	case pgtype.Range[pgtype.Timestamptz], []pgtype.Range[pgtype.Timestamptz],
		multiRange[pgtype.Timestamptz], []multiRange[pgtype.Timestamptz]:
		return sameRangeColumn(a, b, temporalBound[pgtype.Timestamptz](time.Time.Equal))
	case pgtype.Range[pgtype.Int4], []pgtype.Range[pgtype.Int4],
		multiRange[pgtype.Int4], []multiRange[pgtype.Int4]:
		return sameRangeColumn(a, b, equalInt[pgtype.Int4])
	case pgtype.Range[pgtype.Int8], []pgtype.Range[pgtype.Int8],
		multiRange[pgtype.Int8], []multiRange[pgtype.Int8]:
		return sameRangeColumn(a, b, equalInt[pgtype.Int8])
	case pgtype.Point, []pgtype.Point:
		return sameColumn(a, b, func(x, y pgtype.Point) bool {
			return x.Valid == y.Valid && sameVector(x.P, y.P)
		})
	case pgtype.Line, []pgtype.Line:
		return sameColumn(a, b, func(x, y pgtype.Line) bool {
			return x.Valid == y.Valid && sameFloat(x.A, y.A) && sameFloat(x.B, y.B) && sameFloat(x.C, y.C)
		})
	case pgtype.Circle, []pgtype.Circle:
		return sameColumn(a, b, func(x, y pgtype.Circle) bool {
			return x.Valid == y.Valid && sameVector(x.P, y.P) && sameFloat(x.R, y.R)
		})
	case pgtype.Box, []pgtype.Box:
		return sameColumn(a, b, func(x, y pgtype.Box) bool {
			return x.Valid == y.Valid && sameVector(x.P[0], y.P[0]) && sameVector(x.P[1], y.P[1])
		})
	case pgtype.Lseg, []pgtype.Lseg:
		return sameColumn(a, b, func(x, y pgtype.Lseg) bool {
			return x.Valid == y.Valid && sameVector(x.P[0], y.P[0]) && sameVector(x.P[1], y.P[1])
		})
	case pgtype.Path, []pgtype.Path:
		return sameColumn(a, b, func(x, y pgtype.Path) bool {
			return x.Valid == y.Valid && x.Closed == y.Closed && sameSlice(x.P, y.P, sameVector)
		})
	case pgtype.Polygon, []pgtype.Polygon:
		return sameColumn(a, b, func(x, y pgtype.Polygon) bool {
			return x.Valid == y.Valid && sameSlice(x.P, y.P, sameVector)
		})
	default:
		return reflect.DeepEqual(a, b)
	}
}

// PostgreSQL clears the unused low bits of the last byte. Ignore
// padding only for a well-formed value, so edits to malformed buffers
// still reach the database for validation.
func sameBits(a, b pgtype.Bits) bool {
	if a.Valid != b.Valid || a.Len != b.Len || len(a.Bytes) != len(b.Bytes) {
		return false
	}
	used := a.Len % 8
	if used <= 0 || int(a.Len/8)+1 != len(a.Bytes) {
		return slices.Equal(a.Bytes, b.Bytes)
	}
	last := len(a.Bytes) - 1
	return slices.Equal(a.Bytes[:last], b.Bytes[:last]) && a.Bytes[last]>>(8-used) == b.Bytes[last]>>(8-used)
}

func sameVector(x, y pgtype.Vec2) bool {
	return sameFloat(x.X, y.X) && sameFloat(x.Y, y.Y)
}

func sameFloat[F float32 | float64](a, b F) bool { return cmp.Compare(a, b) == 0 }

// A dynamic column can change representation between reads.
func sameColumn[E any](a, b any, equal func(E, E) bool) bool {
	if x, ok := a.([]E); ok {
		return sameSlice(x, b, equal)
	}
	x, ok := a.(E)
	y, other := b.(E)
	return ok && other && equal(x, y)
}

func sameSlice[E any](a []E, other any, equal func(E, E) bool) bool {
	b, ok := other.([]E)
	return ok && (a == nil) == (b == nil) && slices.EqualFunc(a, b, equal)
}
