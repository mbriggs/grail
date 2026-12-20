// Package keycmp compares in-memory row keys without changing SQL arguments.
package keycmp

import (
	"cmp"
	"hash/maphash"
	"math"
	"math/big"
	"reflect"
	"slices"
)

var seed = maphash.MakeSeed()

// Equal compares one key component. PostgreSQL treats all floating NaNs
// as equal, including inside arrays. Keep SQL NULL distinct from empty.
func Equal(a, b any) bool {
	switch x := a.(type) {
	case float32:
		y, ok := b.(float32)
		return ok && cmp.Compare(x, y) == 0
	case float64:
		y, ok := b.(float64)
		return ok && cmp.Compare(x, y) == 0
	case []float32:
		return equalFloats(x, b)
	case []float64:
		return equalFloats(x, b)
	default:
		return reflect.DeepEqual(a, b)
	}
}

func equalFloats[F float32 | float64](a []F, other any) bool {
	b, ok := other.([]F)
	return ok && (a == nil) == (b == nil) && slices.Compare(a, b) == 0
}

// Hash selects candidates for Equal. Native numeric keys contain
// *big.Int coefficients. Go map equality and formatted structs can both use
// the pointer address, even when the coefficients match.
func Hash[T any](parts []T) uint64 {
	var h maphash.Hash
	h.SetSeed(seed)
	for i := range parts {
		hashValue(&h, reflect.ValueOf(parts[i]), 0)
	}
	return h.Sum64()
}

// Only descend into pointers to numeric coefficients. Other pointers (such
// as time zone data) can contain large or cyclic graphs. Skipping a field
// only costs an extra equality check when two keys land in the same bucket.
func hashValue(h *maphash.Hash, v reflect.Value, depth int) {
	// Custom inputs may contain self-referential slices.
	if depth >= 12 {
		return
	}
	switch v.Kind() {
	case reflect.Pointer:
		if v.Type() == reflect.TypeFor[*big.Int]() {
			hashValue(h, v.Elem(), depth+1)
		}
	case reflect.Interface:
		hashValue(h, v.Elem(), depth+1)
	case reflect.Struct:
		for i := range v.NumField() {
			hashValue(h, v.Field(i), depth+1)
		}
	case reflect.Slice, reflect.Array:
		hashSequence(h, v, depth)
	case reflect.String:
		h.WriteString(v.String())
	case reflect.Int, reflect.Int8, reflect.Int16, reflect.Int32, reflect.Int64:
		maphash.WriteComparable(h, v.Int())
	case reflect.Uint, reflect.Uint8, reflect.Uint16, reflect.Uint32, reflect.Uint64:
		maphash.WriteComparable(h, v.Uint())
	case reflect.Float32, reflect.Float64:
		// Go randomizes NaN hashes, even for identical payloads.
		if n := v.Float(); math.IsNaN(n) {
			maphash.WriteComparable(h, math.Float64bits(math.NaN()))
		} else {
			maphash.WriteComparable(h, n)
		}
	case reflect.Bool:
		maphash.WriteComparable(h, v.Bool())
	}
}

func hashSequence(h *maphash.Hash, v reflect.Value, depth int) {
	if v.Type().Elem().Kind() == reflect.Interface {
		// A custom []any can contain itself multiple times.
		maphash.WriteComparable(h, v.Len())
		return
	}
	if v.Kind() == reflect.Slice && v.Type().Elem().Kind() == reflect.Uint8 {
		_, _ = h.Write(v.Bytes())
		return
	}
	for i := range v.Len() {
		hashValue(h, v.Index(i), depth+1)
	}

}
