package pg

import (
	"cmp"
	"reflect"
	"slices"
	"time"

	"github.com/jackc/pgx/v5/pgtype"
)

// Equal implements PostgreSQL value equality for pgtype fields and arrays.
// Generated models pass it explicitly to record change tracking.
func Equal(a, b any) bool {
	switch a.(type) {
	case pgtype.Bits, []pgtype.Bits:
		return sameColumn(a, b, sameBits)
	case pgtype.Numeric, []pgtype.Numeric:
		return sameColumn(a, b, sameDecimal)
	case pgtype.Date, []pgtype.Date:
		return sameColumn(a, b, temporalBound[pgtype.Date](sameDay))
	case pgtype.Timestamp, []pgtype.Timestamp:
		return sameColumn(a, b, temporalBound[pgtype.Timestamp](time.Time.Equal))
	case pgtype.Timestamptz, []pgtype.Timestamptz:
		return sameColumn(a, b, temporalBound[pgtype.Timestamptz](time.Time.Equal))
	case pgtype.Range[pgtype.Numeric], []pgtype.Range[pgtype.Numeric],
		multiRange[pgtype.Numeric], []multiRange[pgtype.Numeric]:
		return sameRangeColumn(a, b, sameDecimal)
	case pgtype.Range[pgtype.Date], []pgtype.Range[pgtype.Date],
		multiRange[pgtype.Date], []multiRange[pgtype.Date]:
		return sameRangeColumn(a, b, temporalBound[pgtype.Date](sameDay))
	case pgtype.Range[pgtype.Timestamp], []pgtype.Range[pgtype.Timestamp],
		multiRange[pgtype.Timestamp], []multiRange[pgtype.Timestamp]:
		return sameRangeColumn(a, b, temporalBound[pgtype.Timestamp](time.Time.Equal))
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
			return x.Valid == y.Valid && (!x.Valid || sameFloat(x.A, y.A) && sameFloat(x.B, y.B) && sameFloat(x.C, y.C))
		})
	case pgtype.Circle, []pgtype.Circle:
		return sameColumn(a, b, func(x, y pgtype.Circle) bool {
			return x.Valid == y.Valid && (!x.Valid || sameVector(x.P, y.P) && sameFloat(x.R, y.R))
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
			return x.Valid == y.Valid && (!x.Valid || x.Closed == y.Closed && sameSlice(x.P, y.P, sameVector))
		})
	case pgtype.Polygon, []pgtype.Polygon:
		return sameColumn(a, b, func(x, y pgtype.Polygon) bool {
			return x.Valid == y.Valid && (!x.Valid || sameSlice(x.P, y.P, sameVector))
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
	return sameFloat(x.X, y.X) && sameFloat(x.Y, y.Y)
}

// A dynamic column can change representation between reads.
func sameColumn[E any](a, b any, equal func(E, E) bool) bool {
	if x, ok := a.([]E); ok {
		return sameSlice(x, b, equal)
	}
	x, ok := a.(E)
	y, other := b.(E)
	return ok && other && equal(x, y)
}

func sameDay(a, b time.Time) bool {
	year, month, day := a.Date()
	y, m, d := b.Date()
	return year == y && month == m && day == d
}

func sameFloat(a, b float64) bool { return cmp.Compare(a, b) == 0 }
func sameSlice[E any](a []E, other any, equal func(E, E) bool) bool {
	b, ok := other.([]E)
	return ok && (a == nil) == (b == nil) && slices.EqualFunc(a, b, equal)
}
