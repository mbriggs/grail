package record

import (
	"slices"

	"github.com/jackc/pgx/v5/pgtype"
)

// The transaction groups work by row, even when RETURNING supplies a
// different representation of a key. Keep SQL arguments intact.
func touchIdentity(keys []any) []any {
	var out []any
	for i, part := range keys {
		var value any
		switch n := part.(type) {
		case pgtype.Numeric:
			value = decimalIdentity(n)
		case []pgtype.Numeric:
			value = keyArray(n, decimalIdentity)
		case pgtype.Interval:
			value = intervalIdentity(n)
		case []pgtype.Interval:
			value = keyArray(n, intervalIdentity)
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

func keyArray[T, K any](src []T, identity func(T) K) []K {
	if src == nil {
		return nil
	}
	dst := make([]K, len(src))
	for i, v := range src {
		dst[i] = identity(v)
	}
	return dst
}

type intervalKey struct {
	days, micros int64
	valid        bool
}

// PostgreSQL compares intervals using 30-day months and 24-hour days.
// Split at midnight to avoid overflowing int64 on large month counts.
func intervalIdentity(v pgtype.Interval) intervalKey {
	if !v.Valid {
		return intervalKey{}
	}
	const day = 86_400_000_000
	days := int64(v.Months)*30 + int64(v.Days) + v.Microseconds/day
	rest := v.Microseconds % day
	if rest < 0 {
		days--
		rest += day
	}
	return intervalKey{days, rest, true}
}
