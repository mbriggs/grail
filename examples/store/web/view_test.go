package web

import (
	"fmt"
	"html/template"
	"net/url"
	"strings"
	"testing"

	"grail/examples/store/inventory"
	"grail/internal/dispatch"
	"grail/internal/testcases"
	"grail/internal/view"
	"grail/web"
)

const editorBody view.Entry[*productsController, *productEditor] = "templates/products/_editor.view"

var editorViews = dispatch.Must(view.Load(files, editorBody))

// The pre-migration template remains a test-only differential oracle.
var original = template.Must(web.Templates().ParseFiles("testdata/form.html"))

func TestEditorBlock(t *testing.T) {
	tpl := editorViews.Snapshot()
	run := testcases.Expect(t, 32)
	for _, id := range []int64{0, 7} {
		for _, invalid := range []bool{false, true} {
			for _, stale := range []bool{false, true} {
				for _, name := range []string{"Tea", "café + tea \" &'< >\x00", "", "🚲"} {
					run(fmt.Sprintf("%d/%t/%t/%q", id, invalid, stale, name), func(t *testing.T) {
						p := editFixture(id, invalid, stale, name)
						want, err := fragment(original, "form", p)
						if err != nil {
							t.Fatal(err)
						}
						// The wrapper now emits PATCH next to the token, ahead of the version.
						if id != 0 {
							old := `<input type="hidden" name="version" value="23">` + "\n" + `<input type="hidden" name="_method" value="PATCH">`
							moved := `<input name="_method" type="hidden" value="PATCH">` + "\n" + `<input type="hidden" name="version" value="23">` + "\n"
							want = template.HTML(strings.Replace(string(want), "\n"+old, moved, 1))
						}
						got, err := editorBody.Render(tpl, p.controller(), &p.productEditor)
						if err != nil || got != want {
							t.Fatalf("id=%d invalid=%t stale=%t name=%q: %v\ngot %s\nwant %s", id, invalid, stale, name, err, got, want)
						}
					})
				}
			}
		}
	}
}

type editorFixture struct {
	productEditor
	Paths        web.Paths
	Token, Alert string
}

func (p editorFixture) controller() *productsController {
	return &productsController{Products: Products{Paths: p.Paths}, Token: p.Token, Alert: p.Alert}
}
func editFixture(id int64, invalid, stale bool, name string) editorFixture {
	p := editorFixture{Paths: "/products", Token: "X+&"}
	if id != 0 {
		p.Version = "23"
	}
	if stale {
		p.Alert = "Reload"
	}
	var submitted url.Values
	if invalid {
		submitted = url.Values{"product[name]": {name}, "product[inventory_count]": {"oops"}}
	}
	f, input := productForm(p.Paths, inventory.Product{ID: id, Name: name, InventoryCount: 9}, submitted)
	if invalid {
		f.Valid(input.Validate())
		f.Summary = []string{name, "Second error"}
	}
	p.Form = f
	return p
}

func BenchmarkEditorBlock(b *testing.B) {
	p := editFixture(7, true, true, "<tea>")
	tpl := editorViews.Snapshot()
	b.Run("original", func(b *testing.B) {
		b.ReportAllocs()
		for b.Loop() {
			if _, err := fragment(original, "form", p); err != nil {
				b.Fatal(err)
			}
		}
	})
	b.Run("partial", func(b *testing.B) {
		b.ReportAllocs()
		for b.Loop() {
			if _, err := editorBody.Render(tpl, p.controller(), &p.productEditor); err != nil {
				b.Fatal(err)
			}
		}
	})
}

func TestStockStatusAcrossPages(t *testing.T) {
	// The same partial receives a loop variable on Index and a record on Show.
	snapshot := productViews.Snapshot()
	c := &productsController{Products: Products{Paths: "/products"}}
	var list productIndex
	var labels []string
	for i, tc := range []struct {
		count int32
		label string
	}{{0, "Out of stock"}, {1, "Low stock"}, {4, "Low stock"}, {5, "In stock"}} {
		id := int64(i + 1)
		list.Products = append(list.Products, productSummary{ID: id, InventoryCount: tc.count})
		label := ">" + tc.label + "</span>"
		labels = append(labels, label)
		body, err := showProduct.Entry.Render(snapshot, c, inventory.Product{ID: id, InventoryCount: tc.count})
		if err != nil || !strings.Contains(string(body), label) {
			t.Fatal(tc, err, body)
		}
	}
	body, err := index.Render(snapshot, c, &list)
	if err != nil {
		t.Fatal(err)
	}
	rows := strings.Split(string(body), "<tr>")
	if len(rows) != len(labels)+2 {
		t.Fatal(body)
	}
	for i, label := range labels {
		if !strings.Contains(rows[i+2], label) {
			t.Fatal(label, rows[i+2])
		}
	}
}
