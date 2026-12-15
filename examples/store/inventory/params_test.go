package inventory

import (
	"net/url"
	"testing"

	"github.com/mbriggs/grail/params"
)

func TestPermitProduct(t *testing.T) {
	input := url.Values{"product[name]": {"Tea"}, "product[inventory_count]": {"5"}, "product[lock_version]": {"7"}, "product[id]": {"1"}}
	selection := params.Permit(Products.Name, Products.InventoryCount)
	draft := Products.New()
	p, err := selection.Apply(draft, input)
	if err != nil || p.Name != "Tea" || p.InventoryCount != 5 || p.LockVersion != 0 || p.ID != 0 || p.revision != &draftProduct {
		t.Fatal(p, err)
	}
	bad, err := selection.Apply(draft, url.Values{"product[inventory_count]": {"1.5"}})
	if err == nil || bad.revision != draft.revision || bad.Name != draft.Name {
		t.Fatal("failed input changed draft", bad, err)
	}
	// Parsing a request cannot give a struct literal permission to insert
	// or update, even when the caller filled in a plausible primary key.
	for _, id := range []int64{0, 7} {
		row, err := selection.Apply(Product{ID: id}, input)
		if err != nil || row.ID != id || row.Name != "Tea" {
			t.Fatal(row, err)
		}
		if _, err := Products.Save(t.Context(), nil, row); err == nil {
			t.Fatal("saved untracked input", row)
		}
	}
}

func BenchmarkPermittedProduct(b *testing.B) {
	form := url.Values{"product[name]": {"Coffee"}, "product[inventory_count]": {"0"}}
	old := Product{ID: 7, Name: "Tea", InventoryCount: 2}
	snapshotProduct(&old)
	selection := params.Permit(Products.Name, Products.InventoryCount)
	b.ReportAllocs()
	for b.Loop() {
		row, err := selection.Apply(old, form)
		if err != nil || row.InventoryCount != 0 || row.Name != "Coffee" {
			b.Fatal(row, err)
		}
	}
}
