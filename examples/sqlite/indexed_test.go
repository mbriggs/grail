package sqlite

import (
	"errors"
	"net/http"
	"net/url"
	"regexp"
	"testing"

	"github.com/mbriggs/grail/examples/sqlite/inventory"
	"github.com/mbriggs/grail/model"
	"github.com/mbriggs/grail/params"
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
				var issues model.Errors[inventory.Product]
				if err := p.bindPacks(inventory.Product{}, &http.Request{PostForm: v}, &issues); err != nil || issues.Len() != 0 || len(p.Packs) != n || len(p.Packs[n-1].Barcodes) != maxBarcodes {
					b.Fatalf("bind %d packs: issues %v, err %v", n, issues, err)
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
		groups, err := packForms.Rows().Parse(packScope, url.Values{packScope + tail: {"x"}})
		if (err == nil) != (m != nil) {
			t.Fatalf("tail %q match %v, err %v", tail, m, err)
		}
		if m == nil {
			return
		}
		parent := packScope + m[1]
		if len(groups) != 1 || groups[0].Scope != parent {
			t.Fatalf("wrong parent %v", groups)
		}
		children := groups[0].Children["barcodes_attributes"]
		if m[2] == "" {
			if len(children) != 0 {
				t.Fatalf("extra children %v", children)
			}
		} else if len(children) != 1 || children[0].Scope != parent+m[2] {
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
	groups, err := packForms.Rows().Parse(packScope, v)

	ordered := func(rows []params.IndexedRow, prefix string) bool {
		return len(rows) == 2 && rows[0].Scope == prefix+"[2]" && rows[1].Scope == prefix+"[10]"
	}
	if err != nil || !ordered(groups, packScope) {
		t.Fatalf("groups %v, err %v", groups, err)
	}
	for _, parent := range groups {
		if !ordered(parent.Children["barcodes_attributes"], parent.Scope+"[barcodes_attributes]") {
			t.Fatalf("codes %v", parent.Children)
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
	if err := page.bindPacks(inventory.Product{}, &http.Request{PostForm: v}, new(model.Errors[inventory.Product])); !errors.Is(err, params.ErrIndexed) {
		t.Fatalf("discarded pack bypassed submitted barcode limit: %v", err)
	}
}
