package sqlcore

import (
	"slices"
	"testing"
)

func FuzzRowHash(f *testing.F) {
	f.Fuzz(func(t *testing.T, s string) {
		a := []byte(s)
		b := slices.Clone(a)
		if !keyEqual(a, b) || keyHash([]any{a}) != keyHash([]any{b}) {
			t.Fatal("copied key changed hash")
		}
	})
}
