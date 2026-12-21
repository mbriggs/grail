package formvalue

import (
	"testing"
)

func TestDateComponents(t *testing.T) {
	bad := Alternates("item", map[string]int{"item[date(1i)]": 1, "item[name]": 2, "other[id][]": 3}, nil, "date")
	if len(bad) != 1 || !bad["date"] {
		t.Fatal(bad)
	}
}

func TestAlternatesIgnoreUnpermittedFields(t *testing.T) {
	parts := map[string]int{"item[ignored][]": 1, "item[date(1i)]": 1}
	bad := Alternates("item", parts, nil, "date")
	if len(bad) != 1 || !bad["date"] {
		t.Fatal(bad)
	}
	if bad := Alternates("item", parts, nil); bad != nil {
		t.Fatal(bad)
	}
}
