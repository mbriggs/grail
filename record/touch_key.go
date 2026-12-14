package record

import (
	"slices"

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
