package inventory

import (
	"net/url"
	"testing"

	"grail/internal/params"
	"grail/model"
)

// Compare the generated table and record entry points without adding
// either to the public generator yet.
func (Product) GrailParams() params.Schema[Product] { return productSchema() }

func productSchema() params.Schema[Product] {
	return params.Schema[Product]{Root: "product", New: Products.New, Bind: bindProduct}
}
func (opsProduct) Permit(fields ...model.Attribute[Product]) params.Selection[Product] {
	return productSchema().Permit(fields...)
}

func bindProduct(p *Product, field model.Attribute[Product], v params.Value) error {
	switch field {
	case Products.Name:
		return params.Set(&p.Name, v)
	case Products.InventoryCount:
		return params.Set(&p.InventoryCount, v)
	default:
		return params.Unsupported
	}
}

func TestPermitProduct(t *testing.T) {
	input := url.Values{"product[name]": {"Tea"}, "product[inventory_count]": {"5"}, "product[lock_version]": {"7"}, "product[id]": {"1"}}
	for _, selection := range []params.Selection[Product]{
		params.Permit(Products.Name, Products.InventoryCount),
		Products.Permit(Products.Name, Products.InventoryCount),
	} {
		p, err := selection.Expect(input)
		if err != nil || p.Name != "Tea" || p.InventoryCount != 5 || p.LockVersion != 0 || p.ID != 0 || p.revision != &draftProduct {
			t.Fatal(p, err)
		}
		bad, err := selection.Expect(url.Values{"product[inventory_count]": {"1.5"}})
		if err == nil || bad.revision != nil {
			t.Fatal("failed input returned a saveable draft", bad, err)
		}
		if _, err := Products.Save(t.Context(), nil, bad); err == nil {
			t.Fatal("saved invalid input")
		}
	}
}

func BenchmarkPermittedProduct(b *testing.B) {
	form := url.Values{"product[name]": {"Coffee"}, "product[inventory_count]": {"0"}}
	old := loadedProduct(Product{ID: 7, Name: "Tea", InventoryCount: 2}).Product
	selection := params.Permit(Products.Name, Products.InventoryCount)
	b.ReportAllocs()
	for b.Loop() {
		row, err := selection.Apply(old, form)
		if err != nil || row.InventoryCount != 0 || row.Name != "Coffee" {
			b.Fatal(row, err)
		}
	}
}
