package record

import (
	"reflect"
	"slices"
	"time"

	"github.com/jackc/pgx/v5/pgtype"
	"github.com/mbriggs/grail/record/internal/identity"
)

type Writable[T, V any] = identity.Writable[T, V]
type Nullable[T, V any] = identity.Nullable[T, V]
type Diff[T any] = identity.Diff[T]

func DateField[T any, V time.Time | []time.Time](field Nullable[T, V]) Nullable[T, V] {
	return identity.DateField(field)
}

func WallTimeField[T any, V time.Time | []time.Time](field Nullable[T, V]) Nullable[T, V] {
	return identity.WallTimeField(field)
}

func Compare[T, V any](d *Diff[T], field Writable[T, V], before, after V) {
	identity.Compare(sameNative, d, field, before, after)
}

func CompareNullable[T, V any](d *Diff[T], field Nullable[T, V], before, after *V) {
	identity.CompareNullable(sameNative, d, field, before, after)
}

func AppendChange[T, V any](fields *Row[T], field Writable[T, V], before, after V, required bool) {
	identity.AppendChange(sameNative, fields, field, before, after, required)
}

func AppendNullableChange[T, V any](fields *Row[T], field Nullable[T, V], before, after *V) {
	identity.AppendNullableChange(sameNative, fields, field, before, after)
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
		return sameRangeColumn(a, b, temporalBound[pgtype.Date](identity.SameDay))
	case pgtype.Range[pgtype.Timestamp], []pgtype.Range[pgtype.Timestamp],
		multiRange[pgtype.Timestamp], []multiRange[pgtype.Timestamp]:
		return sameRangeColumn(a, b, temporalBound[pgtype.Timestamp](identity.SameWallTime))
	case pgtype.Range[pgtype.Timestamptz], []pgtype.Range[pgtype.Timestamptz],
		multiRange[pgtype.Timestamptz], []multiRange[pgtype.Timestamptz]:
		return sameRangeColumn(a, b, temporalBound[pgtype.Timestamptz](time.Time.Equal))
	case pgtype.Range[pgtype.Int4], []pgtype.Range[pgtype.Int4],
		multiRange[pgtype.Int4], []multiRange[pgtype.Int4]:
		return sameRangeColumn(a, b, equalInt[pgtype.Int4])
	case pgtype.Range[pgtype.Int8], []pgtype.Range[pgtype.Int8],
		multiRange[pgtype.Int8], []multiRange[pgtype.Int8]:
		return sameRangeColumn(a, b, equalInt[pgtype.Int8])
	}
	return sameGeometry(a, b)
}
func sameGeometry(a, b any) bool {
	switch a.(type) {
	case pgtype.Point, []pgtype.Point:
		return sameColumn(a, b, func(x, y pgtype.Point) bool {
			return x.Valid == y.Valid && (!x.Valid || sameVector(x.P, y.P))
		})
	case pgtype.Line, []pgtype.Line:
		return sameColumn(a, b, func(x, y pgtype.Line) bool {
			return x.Valid == y.Valid && (!x.Valid || identity.SameFloat(x.A, y.A) && identity.SameFloat(x.B, y.B) && identity.SameFloat(x.C, y.C))
		})
	case pgtype.Circle, []pgtype.Circle:
		return sameColumn(a, b, func(x, y pgtype.Circle) bool {
			return x.Valid == y.Valid && (!x.Valid || sameVector(x.P, y.P) && identity.SameFloat(x.R, y.R))
		})
	case pgtype.Box, []pgtype.Box:
		return sameColumn(a, b, func(x, y pgtype.Box) bool {
			return x.Valid == y.Valid && (!x.Valid || sameVector(x.P[0], y.P[0]) && sameVector(x.P[1], y.P[1]))
		})
	case pgtype.Lseg, []pgtype.Lseg:
		return sameColumn(a, b, func(x, y pgtype.Lseg) bool {
			return x.Valid == y.Valid && (!x.Valid || sameVector(x.P[0], y.P[0]) && sameVector(x.P[1], y.P[1]))
		})
	case pgtype.Path, []pgtype.Path:
		return sameColumn(a, b, func(x, y pgtype.Path) bool {
			return x.Valid == y.Valid && (!x.Valid || x.Closed == y.Closed && identity.SameSlice(x.P, y.P, sameVector))
		})
	case pgtype.Polygon, []pgtype.Polygon:
		return sameColumn(a, b, func(x, y pgtype.Polygon) bool {
			return x.Valid == y.Valid && (!x.Valid || identity.SameSlice(x.P, y.P, sameVector))
		})
	default:
		return reflect.DeepEqual(a, b)
	}
}

// PostgreSQL clears the unused low bits of the last byte. Ignore
// padding only for a well-formed value, so edits to malformed buffers
// still reach the database for validation.
func sameBits(a, b pgtype.Bits) bool {
	if !a.Valid || !b.Valid {
		return a.Valid == b.Valid
	}
	if a.Len != b.Len || len(a.Bytes) != len(b.Bytes) {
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
	return identity.SameFloat(x.X, y.X) && identity.SameFloat(x.Y, y.Y)
}

// A dynamic column can change representation between reads.
func sameColumn[E any](a, b any, equal func(E, E) bool) bool {
	if x, ok := a.([]E); ok {
		return identity.SameSlice(x, b, equal)
	}
	x, ok := a.(E)
	y, other := b.(E)
	return ok && other && equal(x, y)
}
