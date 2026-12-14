package record

import (
	"slices"
	"time"

	"github.com/jackc/pgx/v5/pgtype"
)

type multiRange[T any] = pgtype.Multirange[pgtype.Range[T]]

func sameRangeColumn[T any](a, b any, bound func(T, T) bool) bool {
	equal := func(x, y pgtype.Range[T]) bool {
		// pgx omits the payload for NULL, empty and unbounded ranges.
		if !x.Valid || !y.Valid {
			return x.Valid == y.Valid
		}
		if x.LowerType == pgtype.Empty || y.LowerType == pgtype.Empty {
			return x.LowerType == y.LowerType
		}
		return x.LowerType == y.LowerType && x.UpperType == y.UpperType &&
			(x.LowerType == pgtype.Unbounded || bound(x.Lower, y.Lower)) &&
			(x.UpperType == pgtype.Unbounded || bound(x.Upper, y.Upper))
	}
	switch a.(type) {
	case multiRange[T], []multiRange[T]:
		return sameColumn(a, b, func(x, y multiRange[T]) bool {
			return (x == nil) == (y == nil) && slices.EqualFunc(x, y, equal)
		})
	default:
		return sameColumn(a, b, equal)
	}
}

func temporalBound[T pgtype.Date | pgtype.Timestamp | pgtype.Timestamptz](equal func(time.Time, time.Time) bool) func(T, T) bool {
	return func(a, b T) bool {
		// All three pgx wrappers share the same validity and infinity flags.
		x, y := pgtype.Date(a), pgtype.Date(b)
		if !x.Valid || !y.Valid {
			return x.Valid == y.Valid
		}
		return x.InfinityModifier == y.InfinityModifier &&
			(x.InfinityModifier != pgtype.Finite || equal(x.Time, y.Time))
	}
}

func equalInt[T pgtype.Int4 | pgtype.Int8](x, y T) bool { return x == y }
