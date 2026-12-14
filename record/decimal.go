package record

import (
	"strings"

	"github.com/jackc/pgx/v5/pgtype"
)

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
