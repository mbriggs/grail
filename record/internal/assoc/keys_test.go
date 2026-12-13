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
