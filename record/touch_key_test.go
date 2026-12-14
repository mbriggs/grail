package record

import (
	"math"
	"math/big"
	"reflect"
	"testing"

	"github.com/jackc/pgx/v5/pgtype"
	"grail/internal/testdb"
)

func TestDecimalTouchIdentity(t *testing.T) {
	// Independent oracle in thousandths. Both maps must be functions:
	// equal amounts share a key, and different amounts never share one.
	byAmount := map[int64]decimalKey{}
	byKey := map[decimalKey]int64{}
	unit := int64(1)
	for exp := int32(-3); exp <= 3; exp++ {
		for i := int64(-125); i <= 125; i++ {
			n := pgtype.Numeric{Int: big.NewInt(i), Exp: exp, Valid: true}
			key, amount := decimalIdentity(n), i*unit
			if prev, ok := byAmount[amount]; ok && prev != key {
				t.Fatalf("%d thousandths split into %v and %v", amount, prev, key)
			}
			if prev, ok := byKey[key]; ok && prev != amount {
				t.Fatalf("%v matches both %d and %d thousandths", key, prev, amount)
			}
			byAmount[amount], byKey[key] = key, amount
		}
		unit *= 10
	}
	for _, n := range []pgtype.Numeric{{}, {Valid: true, NaN: true}, {Valid: true, InfinityModifier: pgtype.Infinity}, {Valid: true, InfinityModifier: pgtype.NegativeInfinity}} {
		key := decimalIdentity(n)
		if _, ok := byKey[key]; ok {
			t.Fatal("special value collision", n)
		}
		byKey[key] = 0
	}
}

func TestCompositeTouchIdentity(t *testing.T) {
	n := pgtype.Numeric{Int: big.NewInt(10), Exp: -1, Valid: true}
	one := pgtype.Numeric{Int: big.NewInt(1), Valid: true}
	parts := []any{"a", n, []pgtype.Numeric{n, {Valid: true}}}
	key := touchIdentity(parts)
	if !reflect.DeepEqual(key, touchIdentity([]any{"a", one, []pgtype.Numeric{one, {Int: big.NewInt(0), Valid: true}}})) {
		t.Fatal("numeric array scale changed identity")
	}
	if !reflect.DeepEqual(parts, []any{"a", n, []pgtype.Numeric{n, {Valid: true}}}) || n.Int.Int64() != 10 {
		t.Fatal("SQL arguments changed")
	}
	if reflect.DeepEqual(touchIdentity([]any{[]pgtype.Numeric(nil)}), touchIdentity([]any{[]pgtype.Numeric{}})) {
		t.Fatal("NULL array matched empty array")
	}
}

// PostgreSQL decides which values share a row. Check both scalar and
// array keys without using the Go implementation to derive expectations.
func TestFloatTouchIdentity(t *testing.T) {
	t.Parallel()
	db := testdb.Postgres(t)
	values := []float64{
		math.NaN(), math.Float64frombits(0xfff8000000000002),
		math.Inf(-1), math.Inf(1), 0, math.Copysign(0, -1),
		-1, 1, math.Nextafter(1, 2), math.SmallestNonzeroFloat32, math.MaxFloat32,
	}
	rows, err := db.Query(t.Context(), `
		WITH samples AS (SELECT * FROM unnest($1::float8[]) WITH ORDINALITY AS x(v,i))
		SELECT a.i-1, b.i-1, a.v = b.v, a.v::real = b.v::real
		FROM samples a CROSS JOIN samples b`, values)
	if err != nil {
		t.Fatal(err)
	}
	defer rows.Close()
	count := 0
	for rows.Next() {
		var i, j int
		var double, single bool
		if err := rows.Scan(&i, &j, &double, &single); err != nil {
			t.Fatal(err)
		}
		a, b := values[i], values[j]
		x, y := float32(a), float32(b)
		for _, tc := range []struct {
			a, b  any
			equal bool
		}{
			{a, b, double}, {[]float64{a}, []float64{b}, double},
			{x, y, single}, {[]float32{x}, []float32{y}, single},
		} {
			if reflect.DeepEqual(touchIdentity([]any{tc.a}), touchIdentity([]any{tc.b})) != tc.equal {
				t.Fatalf("%T %v vs %v: PostgreSQL equality %t", tc.a, tc.a, tc.b, tc.equal)
			}
		}
		count++
	}
	if rows.Err() != nil || count != len(values)*len(values) {
		t.Fatal(count, rows.Err())
	}
}
