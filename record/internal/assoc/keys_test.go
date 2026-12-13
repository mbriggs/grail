package assoc

import (
	"slices"
	"testing"

	"grail/arel"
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
