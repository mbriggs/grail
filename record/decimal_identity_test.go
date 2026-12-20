package record

import (
	"math/big"
	"testing"

	"github.com/jackc/pgx/v5/pgtype"
)

func TestDecimalIdentity(t *testing.T) {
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
