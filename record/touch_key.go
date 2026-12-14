package record

import (
	"slices"
	"strings"

	"github.com/jackc/pgx/v5/pgtype"
)

// The transaction groups work by row, even when RETURNING supplies a
// different numeric scale. Leave SQL arguments and model values intact.
func touchIdentity(keys []any) []any {
	var out []any
	for i, part := range keys {
		var value any
		switch n := part.(type) {
		case pgtype.Numeric:
			value = decimalIdentity(n)
		case []pgtype.Numeric:
			if n == nil {
				continue
			}
			items := make([]decimalKey, len(n))
			for j := range n {
				items[j] = decimalIdentity(n[j])
			}
			value = items
		default:
			continue
		}
		if out == nil {
			out = slices.Clone(keys)
		}
		out[i] = value
	}
	if out == nil {
		return keys
	}
	return out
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
