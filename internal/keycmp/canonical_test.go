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
		{uintptr(17), uintptr(17)},
		{pgtype.Numeric{}, pgtype.Numeric{}},
		{pgtype.Numeric{Valid: true, NaN: true}, pgtype.Numeric{Valid: true, NaN: true}},
		{pgtype.Numeric{Valid: true, InfinityModifier: pgtype.Infinity}, pgtype.Numeric{Valid: true, InfinityModifier: pgtype.Infinity}},
		{pgtype.Numeric{Valid: true}, pgtype.Numeric{Valid: true, Int: big.NewInt(0), Exp: -8}},
		{struct{ Value any }{17.25}, struct{ Value any }{17.25}},
		{big.NewInt(121), big.NewInt(121)},
		{complex(3, -4), complex(3, -4)},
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
	if keycmp.Equal(pgtype.Numeric{Valid: true, InfinityModifier: pgtype.NegativeInfinity}, pgtype.Numeric{Valid: true, InfinityModifier: pgtype.Infinity}) {
		t.Fatal("opposite infinities matched")
	}
	if keycmp.Hash([]string{"ab", "c"}) == keycmp.Hash([]string{"a", "bc"}) {
		t.Fatal("component boundaries lost")
	}
}

func TestCompositeKeys(t *testing.T) {
	type opaque struct {
		metadata map[string]string
		callback func()
		target   *int
		label    string
		number   uint64
		active   bool
	}
	n := 3
	x := opaque{label: "label", active: true, number: 42, metadata: map[string]string{"a": "b"}, target: &n}
	y := x
	if !keycmp.Equal(x, y) || keycmp.Hash([]opaque{x}) != keycmp.Hash([]opaque{y}) {
		t.Fatal("copied key differs")
	}
	y.target = nil
	if keycmp.Equal(x, y) {
		t.Fatal("distinct pointer fields matched")
	}
	y = x
	y.callback = func() {}
	if keycmp.Equal(x, y) {
		t.Fatal("non-nil function matched")
	}
	if !keycmp.Equal(map[string]int{"k": 1}, map[string]int{"k": 1}) {
		t.Fatal("equivalent maps differ")
	}
}
