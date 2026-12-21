package formvalue

import (
	"strings"
	"testing"
)

func FuzzNestedFields(f *testing.F) {
	f.Fuzz(func(t *testing.T, s string) {
		if strings.ContainsAny(s, "](") {
			return
		}
		bad := Alternates("user", map[string]int{"user[" + s + "][]": 1}, nil, s)
		if !bad[s] {
			t.Fatal(bad)
		}
	})
}
