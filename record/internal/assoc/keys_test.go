package assoc

import (
	"fmt"
	"math"
	"math/big"
	"reflect"
	"slices"
	"testing"
	"time"

	"github.com/jackc/pgx/v5/pgtype"
	"github.com/mbriggs/grail/arel"
)

func TestOwnerKeys(t *testing.T) {
	type owner struct {
		a, b string
		data []byte
	}
	path := Association[owner, struct{}, struct{}, struct{}]{key: func(o *owner) []arel.Argument {
		if o.data == nil {
			return nil
		}
		return []arel.Argument{arel.Arg("pg_catalog", "text", o.a), arel.Arg("pg_catalog", "text", o.b), arel.Arg("pg_catalog", "bytea", o.data)}
	}}
	rows := []*owner{{"a b", "c", []byte{1}}, {"a", "b c", []byte{1}}, {"a b", "c", []byte{1}}, {}, {"a b", "c", []byte{2}}}
	keys, slots := path.ownerKeys(rows)
	if len(keys) != 3 || !slices.Equal(slots, []int{1, 2, 1, 0, 3}) {
		t.Fatal(slots)
	}
}

func TestKeyCapacity(t *testing.T) {
	for _, tc := range []struct {
		dialect       arel.Dialect
		target, limit int
	}{{arel.SQLite, 900, 32766}, {arel.PostgreSQL, 8192, 65535}} {
		for _, width := range []int{1, 2, 3, 7, 16, 32} {
			previous := tc.target / width
			for fixed := 0; fixed <= tc.limit+1; fixed++ {
				n, err := keyCapacity(tc.dialect, width, fixed)
				if fixed+width > tc.limit {
					if err == nil || n != 0 {
						t.Fatalf("limit %d accepted %d + %d", tc.limit, fixed, width)
					}
					continue
				}
				// Larger scopes cannot increase the number of keys. The
				// engine limit must hold even for a nearly full statement.
				if err != nil || n <= 0 || n > previous || n*width+fixed > tc.limit {
					t.Fatalf("limit %d, fixed %d, width %d: %d keys, %v", tc.limit, fixed, width, n, err)
				}
				if fixed <= tc.target/2 && (n*width+fixed > tc.target || (n+1)*width+fixed <= tc.target) {
					t.Fatalf("did not fill target %d with %d fixed and %d keys of width %d", tc.target, fixed, n, width)
				}
				previous = n
			}
		}
	}
}

// A linear search is independent of both the hash and Go map equality.
func TestKeyIdentity(t *testing.T) {
	var input [][]arel.Argument
	for i := int64(0); i < 48; i++ {
		n := pgtype.Numeric{Int: big.NewInt(i % 7), Exp: -2, Valid: true}
		for _, v := range []any{n, []pgtype.Numeric{n}, pgtype.Numeric{NaN: true, Valid: true},
			math.Copysign(0, float64(i%2)-1), []byte(nil), []byte{}, [2]int{1, 2}, i % 3} {
			part := arel.Arg("schema", "key", v)
			input = append(input, []arel.Argument{part}, []arel.Argument{part, arel.Arg("", "id", i%3)})
		}
	}
	var want [][]arel.Argument
	var slots []int
	for _, key := range input {
		i := slices.IndexFunc(want, func(k []arel.Argument) bool { return reflect.DeepEqual(k, key) })
		if i < 0 {
			i = len(want)
			want = append(want, key)
		}
		slots = append(slots, i+1)
	}
	got, positions := UniqueKeys(input, func(k []arel.Argument) []arel.Argument { return k })
	if !reflect.DeepEqual(got, want) || !slices.Equal(positions, slots) {
		t.Fatalf("got %d unique keys, want %d in first-seen order", len(got), len(want))
	}
}

func TestEquivalentOwnerKeys(t *testing.T) {
	nan, other := math.NaN(), math.Float64frombits(0xfff8000000000002)
	instant := time.Now()
	groups := [][]any{
		{instant, instant.UTC()},
		{pgtype.Numeric{Int: big.NewInt(10), Exp: -1, Valid: true}, pgtype.Numeric{Int: big.NewInt(1), Valid: true}},
		{nan, other}, {float32(nan), float32(other)},
		{[]float64{nan, 0}, []float64{other, math.Copysign(0, -1)}},
		{[]float32{float32(nan)}, []float32{float32(other)}},
		{[]float64{nan, 1}}, {[]float64{}}, {[]float64(nil)}, {math.Inf(1)}, {math.Inf(-1)},
	}
	var input [][]arel.Argument
	var want []int
	for i, group := range groups {
		for _, v := range group {
			input = append(input, []arel.Argument{arel.Arg("schema", "key", v)})
			want = append(want, i+1)
		}
	}
	keys, slots := UniqueKeys(input, func(key []arel.Argument) []arel.Argument { return key })
	if len(keys) != len(groups) || !slices.Equal(slots, want) {
		t.Fatalf("owner slots %v, want %v", slots, want)
	}
}

func BenchmarkUniqueKeys(b *testing.B) {
	for _, width := range []int{1, 2} {
		for _, count := range []int{64, 1024} {
			b.Run(fmt.Sprintf("columns=%d/unique=%d", width, count), func(b *testing.B) {
				input := make([][]arel.Argument, 1024)
				for i := range input {
					key := []arel.Argument{arel.Arg("pg_catalog", "int8", int64(i%count)), arel.Arg("pg_catalog", "text", "demo")}
					input[i] = key[:width]
				}
				b.ReportAllocs()
				for b.Loop() {
					keys, _ := UniqueKeys(input, func(key []arel.Argument) []arel.Argument { return key })
					if len(keys) != count {
						b.Fatal(len(keys))
					}
				}
			})
		}
	}
}
