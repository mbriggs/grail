// Package keycmp compares in-memory row keys without changing SQL arguments.
package keycmp

import (
	"cmp"
	"hash/maphash"
	"math"
	"math/big"
	"reflect"
	"strconv"
	"strings"
	"time"
)

var seed = maphash.MakeSeed()

// Equal compares one key component. PostgreSQL treats all floating NaNs
// as equal, including inside arrays. Keep SQL NULL distinct from empty.
func Equal(a, b any) bool {
	return equalValue(reflect.ValueOf(a), reflect.ValueOf(b), 0)
}

func numeric(v reflect.Value) (string, bool) {
	if !v.IsValid() || v.Type().PkgPath() != "github.com/jackc/pgx/v5/pgtype" || v.Type().Name() != "Numeric" {
		return "", false
	}
	if !v.FieldByName("Valid").Bool() {
		return "null", true
	}
	if v.FieldByName("NaN").Bool() {
		return "nan", true
	}
	if n := v.FieldByName("InfinityModifier").Int(); n != 0 {
		if n < 0 {
			return "-inf", true
		}
		return "inf", true
	}
	coefficient, _ := v.FieldByName("Int").Interface().(*big.Int)
	if coefficient == nil {
		return "0", true
	}
	if coefficient.Sign() == 0 {
		return "0", true
	}
	digits := coefficient.String()
	trimmed := strings.TrimRight(digits, "0")
	exp := v.FieldByName("Exp").Int() + int64(len(digits)-len(trimmed))
	return trimmed + "e" + strconv.FormatInt(exp, 10), true
}

func equalValue(a, b reflect.Value, depth int) bool {
	if !a.IsValid() || !b.IsValid() {
		return a.IsValid() == b.IsValid()
	}
	if a.Type() != b.Type() {
		return false
	}
	if a.CanInterface() && b.CanInterface() {
		if x, ok := a.Interface().(time.Time); ok {
			return x.Round(0).Equal(b.Interface().(time.Time).Round(0))
		}
		if x, ok := numeric(a); ok {
			y, _ := numeric(b)
			return x == y
		}
	}
	return equalKind(a, b, depth)
}

func equalKind(a, b reflect.Value, depth int) bool {
	switch a.Kind() {
	case reflect.Invalid:
		return true
	case reflect.Int, reflect.Int8, reflect.Int16, reflect.Int32, reflect.Int64,
		reflect.Uint, reflect.Uint8, reflect.Uint16, reflect.Uint32, reflect.Uint64, reflect.Uintptr,
		reflect.String, reflect.Bool:
		return a.Equal(b)
	case reflect.Float32, reflect.Float64:
		return cmp.Compare(a.Float(), b.Float()) == 0
	case reflect.Interface:
		return equalValue(a.Elem(), b.Elem(), depth+1)
	case reflect.Array, reflect.Slice:
		return equalSequence(a, b, depth)
	case reflect.Struct:
		for i := 0; i < a.NumField(); i++ {
			if !equalValue(a.Field(i), b.Field(i), depth+1) {
				return false
			}
		}
		return true
	case reflect.Complex64, reflect.Complex128, reflect.Chan, reflect.Func, reflect.Map, reflect.Pointer, reflect.UnsafePointer:
		return equalOpaque(a, b)
	}
	return false
}

func equalSequence(a, b reflect.Value, depth int) bool {
	if a.Kind() == reflect.Slice && a.IsNil() != b.IsNil() {
		return false
	}
	if a.Len() != b.Len() {
		return false
	}
	if depth >= 64 && a.CanInterface() && b.CanInterface() {
		return reflect.DeepEqual(a.Interface(), b.Interface())
	}
	for i := 0; i < a.Len(); i++ {
		if !equalValue(a.Index(i), b.Index(i), depth+1) {
			return false
		}
	}
	return true
}

func equalOpaque(a, b reflect.Value) bool {
	if a.CanInterface() && b.CanInterface() {
		return reflect.DeepEqual(a.Interface(), b.Interface())
	}
	// Opaque fields cannot be converted to interfaces. Compare their
	// values where Go permits it, and handle maps and functions explicitly.
	if a.Kind() == reflect.Map {
		return a.Pointer() == b.Pointer()
	}
	if a.Kind() == reflect.Func {
		return a.IsNil() && b.IsNil()
	}
	return a.Equal(b)
}

// Hash selects candidates for Equal. Native numeric keys contain
// *big.Int coefficients. Go map equality and formatted structs can both use
// the pointer address, even when the coefficients match.
func Hash[T any](parts []T) uint64 {
	return HashBy(parts, func(v T) any { return v })
}

// HashBy hashes the values used by the caller's equality comparison.
func HashBy[T any](parts []T, value func(T) any) uint64 {
	var h maphash.Hash
	h.SetSeed(seed)
	for i := range parts {
		hashValue(&h, reflect.ValueOf(value(parts[i])), 0)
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
	if v.IsValid() && v.CanInterface() {
		if t, ok := v.Interface().(time.Time); ok {
			maphash.WriteComparable(h, t.Unix())
			maphash.WriteComparable(h, t.Nanosecond())
			return
		}
		if n, ok := numeric(v); ok {
			maphash.WriteComparable(h, len(n))
			_, _ = h.WriteString(n)
			return
		}
	}
	hashKind(h, v, depth)
}

func hashKind(h *maphash.Hash, v reflect.Value, depth int) {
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
		maphash.WriteComparable(h, len(v.String()))
		_, _ = h.WriteString(v.String())
	case reflect.Int, reflect.Int8, reflect.Int16, reflect.Int32, reflect.Int64:
		maphash.WriteComparable(h, v.Int())
	case reflect.Uint, reflect.Uint8, reflect.Uint16, reflect.Uint32, reflect.Uint64, reflect.Uintptr:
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
	case reflect.Invalid, reflect.Complex64, reflect.Complex128, reflect.Chan, reflect.Func, reflect.Map, reflect.UnsafePointer:
		// These values share a bucket. Equal checks them without following pointer graphs.
	}
}

func hashSequence(h *maphash.Hash, v reflect.Value, depth int) {
	maphash.WriteComparable(h, v.Len())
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
