package record

import (
	"math"
	"math/big"
	"reflect"
	"testing"

	"github.com/jackc/pgx/v5/pgtype"
	"github.com/mbriggs/grail/internal/testdb"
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

func TestIntervalTouchIdentity(t *testing.T) {
	t.Parallel()
	db := testdb.Postgres(t)
	values := []pgtype.Interval{{}}
	for _, months := range []int32{math.MinInt32, -1, 0, 1, math.MaxInt32} {
		for _, days := range []int32{math.MinInt32, -30, -1, 0, 1, 30, math.MaxInt32} {
			for _, micros := range []int64{math.MinInt64, -86_400_000_001, -1, 0, 1, 86_399_999_999, math.MaxInt64} {
				values = append(values, pgtype.Interval{Months: months, Days: days, Microseconds: micros, Valid: true})
			}
		}
	}
	rows, err := db.Query(t.Context(), `
		WITH samples AS (SELECT * FROM unnest($1::interval[]) WITH ORDINALITY AS x(v,i))
		SELECT a.i-1, b.i-1, a.v IS NOT DISTINCT FROM b.v
		FROM samples a CROSS JOIN samples b`, values)
	if err != nil {
		t.Fatal(err)
	}
	defer rows.Close()
	count := 0
	for rows.Next() {
		var i, j int
		var equal bool
		if err := rows.Scan(&i, &j, &equal); err != nil {
			t.Fatal(err)
		}
		if (intervalIdentity(values[i]) == intervalIdentity(values[j])) != equal {
			t.Fatalf("PostgreSQL equality %t for %v and %v", equal, values[i], values[j])
		}
		count++
	}
	if count != len(values)*len(values) || rows.Err() != nil {
		t.Fatal(count, rows.Err())
	}
}
