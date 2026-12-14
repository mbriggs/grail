package record

import (
	"slices"
	"strings"

	"github.com/jackc/pgx/v5/pgtype"
)

type decimalRange = pgtype.Range[pgtype.Numeric]
type decimalMultirange = pgtype.Multirange[decimalRange]

// pgx omits the payload for NULL, empty and unbounded ranges.
func sameDecimalRange(a, b decimalRange) bool {
	if !a.Valid || !b.Valid {
		return a.Valid == b.Valid
	}
	if a.LowerType == pgtype.Empty || b.LowerType == pgtype.Empty {
		return a.LowerType == b.LowerType
	}
	return a.LowerType == b.LowerType && a.UpperType == b.UpperType &&
		(a.LowerType == pgtype.Unbounded || sameDecimal(a.Lower, b.Lower)) &&
		(a.UpperType == pgtype.Unbounded || sameDecimal(a.Upper, b.Upper))
}

func sameDecimalMultirange(a, b decimalMultirange) bool {
	return (a == nil) == (b == nil) && slices.EqualFunc(a, b, sameDecimalRange)
}

// Most snapshots have matching scales. Compare their coefficients directly
// without allocating decimal strings or converting through floating point.
func sameDecimal(a, b pgtype.Numeric) bool {
	finite := func(n pgtype.Numeric) bool {
		return n.Valid && !n.NaN && n.InfinityModifier == pgtype.Finite && n.Int != nil
	}
	if a.Exp == b.Exp && finite(a) && finite(b) {
		return a.Int.Cmp(b.Int) == 0
	}
	return decimalIdentity(a) == decimalIdentity(b)
}

type decimalKey struct {
	digits   string
	exponent int64
}

// Strip trailing coefficient zeros without expanding a potentially large
// exponent. PostgreSQL treats all numeric NaNs as equal.
func decimalIdentity(n pgtype.Numeric) decimalKey {
	switch {
	case !n.Valid:
		return decimalKey{}
	case n.NaN:
		return decimalKey{digits: "NaN"}
	case n.InfinityModifier == pgtype.Infinity:
		return decimalKey{digits: "Infinity"}
	case n.InfinityModifier == pgtype.NegativeInfinity:
		return decimalKey{digits: "-Infinity"}
	case n.Int == nil || n.Int.Sign() == 0:
		return decimalKey{digits: "0"}
	}
	raw := n.Int.String()
	digits := strings.TrimRight(raw, "0")
	return decimalKey{digits, int64(n.Exp) + int64(len(raw)-len(digits))}
}
