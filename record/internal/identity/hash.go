package identity

import (
	"hash/maphash"
	"math/big"
	"reflect"
)

var seed = maphash.MakeSeed()

// Hash selects candidates for reflect.DeepEqual. Native numeric keys contain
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
		if v.Type().Elem().Kind() == reflect.Interface {
			// A custom []any can contain itself multiple times.
			maphash.WriteComparable(h, v.Len())
			return
		}
		if v.Kind() == reflect.Slice && v.Type().Elem().Kind() == reflect.Uint8 {
			h.Write(v.Bytes())
			return
		}
		for i := range v.Len() {
			hashValue(h, v.Index(i), depth+1)
		}
	case reflect.String:
		h.WriteString(v.String())
	case reflect.Int, reflect.Int8, reflect.Int16, reflect.Int32, reflect.Int64:
		maphash.WriteComparable(h, v.Int())
	case reflect.Uint, reflect.Uint8, reflect.Uint16, reflect.Uint32, reflect.Uint64:
		maphash.WriteComparable(h, v.Uint())
	case reflect.Float32, reflect.Float64:
		maphash.WriteComparable(h, v.Float())
	case reflect.Bool:
		maphash.WriteComparable(h, v.Bool())
	}
}
