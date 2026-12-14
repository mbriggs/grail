package record

import (
	"math"
	"slices"

	"github.com/jackc/pgx/v5/pgtype"
)

// The transaction groups work by row, even when RETURNING supplies a
// different numeric scale or NaN payload. Keep SQL arguments intact.
func touchIdentity(keys []any) []any {
	var out []any
	for i, part := range keys {
		var value any
		switch n := part.(type) {
		case pgtype.Numeric:
			value = decimalIdentity(n)
		case []pgtype.Numeric:
			value = arrayIdentity(n, decimalIdentity)
		case float32:
			value = floatIdentity(n)
		case float64:
			value = floatIdentity(n)
		case []float32:
			value = arrayIdentity(n, floatIdentity[float32])
		case []float64:
			value = arrayIdentity(n, floatIdentity[float64])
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

// PostgreSQL groups all floating NaNs together and both signs of zero
// together. A typed bit pattern keeps those keys reflexive in Go too.
type floatKey[F float32 | float64] uint64

func floatIdentity[F float32 | float64](n F) floatKey[F] {
	if n == 0 {
		return 0
	}
	if math.IsNaN(float64(n)) {
		return floatKey[F](math.Float64bits(math.NaN()))
	}
	return floatKey[F](math.Float64bits(float64(n)))
}

func arrayIdentity[T, K any](values []T, key func(T) K) []K {
	if values == nil {
		return nil
	}
	out := make([]K, len(values))
	for i, v := range values {
		out[i] = key(v)
	}
	return out
}
