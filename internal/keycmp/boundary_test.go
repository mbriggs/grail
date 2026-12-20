package keycmp

import (
	"slices"
	"testing"
)

func FuzzRowHash(f *testing.F) {
	f.Fuzz(func(t *testing.T, s string) {
		a := []byte(s)
		b := slices.Clone(a)
		if !Equal(a, b) || Hash([]any{a}) != Hash([]any{b}) {
			t.Fatal("copied key changed hash")
		}
	})
}
