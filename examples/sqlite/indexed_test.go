package sqlite

import (
	"errors"
	"net/url"
	"regexp"
	"slices"
	"testing"

	"github.com/mbriggs/grail/examples/sqlite/inventory"
	"github.com/mbriggs/grail/record"
)

func BenchmarkPackBinding(b *testing.B) {
	for _, n := range []int{1, maxPacks} {
		b.Run(packInput(n, "label"), func(b *testing.B) {
			v := url.Values{}
			for i := range n {
				v.Set(packInput(i, "label"), "box")
				v.Set(packInput(i, "units"), "12")
				for j := range maxBarcodes {
					v.Set(barcodeInput(i, j, "code"), "0012")
				}
			}
			b.ReportAllocs()
			for b.Loop() {
				var p locationPage
				if ok, err := p.bindPacks(inventory.Product{}, v); err != nil || !ok || len(p.Packs) != n || len(p.Packs[n-1].Barcodes) != maxBarcodes {
					b.Fatalf("bind %d packs: valid %v, err %v", n, ok, err)
				}
			}
		})
	}
}

// Compare the grouping pass with the complete wire grammar, including
// child-only submissions where there is no separate parent field.
func FuzzPackScopes(f *testing.F) {
	const index = "\\[(?:0|[1-9][0-9]*)\\]"
	grammar := regexp.MustCompile(`^(` + index + `)(?:\[(?:label|units|id|_destroy)\]|(\[barcodes_attributes\]` + index + `)\[(?:code|id|_destroy)\])$`)
	for _, tail := range []string{
		"[0][label]", "[42][barcodes_attributes][9][code]", "[1][code]",
		"[-1][id]", "[00][units]", "[1][barcodes_attributes][01][id]",
		"[1][barcodes_attributes][0][label]", "[1][id][]", "[1][id]\x00",
	} {
		f.Add(tail)
	}
	f.Fuzz(func(t *testing.T, tail string) {
		m := grammar.FindStringSubmatch(tail)
		groups, err := packScopes(url.Values{packScope + tail: {"x"}})
		if (err == nil) != (m != nil) {
			t.Fatalf("tail %q match %v, err %v", tail, m, err)
		}
		if m == nil {
			return
		}
		parent := packScope + m[1]
		children, ok := groups[parent]
		if !ok || len(groups) != 1 {
			t.Fatalf("wrong parent %v", groups)
		}
		if m[2] == "" {
			if len(children) != 0 {
				t.Fatalf("extra children %v", children)
			}
		} else if _, ok := children[parent+m[2]]; !ok || len(children) != 1 {
			t.Fatalf("wrong children %v", children)
		}
	})
}

func TestPackScopes(t *testing.T) {
	v := url.Values{}
	for _, i := range []int{10, 2} {
		v.Set(packInput(i, "label"), "box")
		for _, j := range []int{10, 2} {
			v.Set(barcodeInput(i, j, "code"), "")
		}
	}
	groups, err := packScopes(v)
	if err != nil || !slices.Equal(groups.ordered(), []string{packScope + "[2]", packScope + "[10]"}) {
		t.Fatalf("groups %v, err %v", groups, err)
	}
	for parent, codes := range groups {
		prefix := parent + "[barcodes_attributes]"
		if !slices.Equal(codes.ordered(), []string{prefix + "[2]", prefix + "[10]"}) {
			t.Fatalf("codes %v", codes)
		}
	}
}
func TestDiscardedPackLimit(t *testing.T) {
	v := url.Values{}
	v.Set(packInput(2, "_destroy"), "1")
	for j := range maxBarcodes + 1 {
		v.Set(barcodeInput(2, j, "code"), "")
	}
	var page locationPage
	if _, err := page.bindPacks(inventory.Product{}, v); !errors.Is(err, record.ErrStale) {
		t.Fatalf("discarded pack bypassed submitted barcode limit: %v", err)
	}
}
