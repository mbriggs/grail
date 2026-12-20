package keycmp_test

import (
	"math"
	"math/big"
	"testing"
	"time"

	"github.com/jackc/pgx/v5/pgtype"
	"github.com/mbriggs/grail/internal/keycmp"
)

func TestCanonicalKeys(t *testing.T) {
	now := time.Now()
	for _, tc := range []struct{ a, b any }{
		{now, now.Round(0).In(time.FixedZone("other", 3600))},
		{pgtype.Numeric{Int: big.NewInt(120), Exp: -2, Valid: true}, pgtype.Numeric{Int: big.NewInt(12), Exp: -1, Valid: true}},
		{[][]float64{{math.NaN()}}, [][]float64{{math.Float64frombits(0xfff8000000000002)}}},
	} {
		if !keycmp.Equal(tc.a, tc.b) {
			t.Fatalf("equivalent %T keys differ", tc.a)
		}
		if keycmp.Hash([]any{tc.a}) != keycmp.Hash([]any{tc.b}) {
			t.Fatalf("equivalent %T hashes differ", tc.a)
		}
	}
	if keycmp.Hash([]string{"ab", "c"}) == keycmp.Hash([]string{"a", "bc"}) {
		t.Fatal("component boundaries lost")
	}
}
