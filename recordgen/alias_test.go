package recordgen

import "testing"

func TestLinkAlias(t *testing.T) {
	const base = "_grail_link"
	for _, names := range [][2]string{{base, base + "_"}, {base + "_", base}} {
		if alias := linkAlias(names[0], names[1]); alias != base+"__" {
			t.Fatal(alias)
		}
	}
}
