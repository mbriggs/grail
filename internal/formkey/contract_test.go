package formkey

import (
	"testing"
)

func TestDateComponents(t *testing.T) {
	bad := Alternates("item", map[string]int{"item[date(1i)]": 1, "item[name]": 2, "other[id][]": 3}, nil)
	if len(bad) != 1 || !bad["date"] {
		t.Fatal(bad)
	}
}
