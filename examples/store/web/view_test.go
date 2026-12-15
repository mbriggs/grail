package web

import (
	"fmt"
	"html/template"
	"net/url"
	"strings"
	"testing"

	"grail/examples/store/inventory"
	"grail/internal/testcases"
	"grail/web"
)

// The pre-migration template remains a test-only differential oracle.
var original = template.Must(web.Templates().ParseFiles("testdata/form.html"))

func TestEditorBlock(t *testing.T) {
	tpl := productViews.Snapshot()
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
						got, err := editor.Render(tpl, editorView{}, &p)
						if err != nil || got != want {
							t.Fatalf("id=%d invalid=%t stale=%t name=%q: %v\ngot %s\nwant %s", id, invalid, stale, name, err, got, want)
						}
					})
				}
			}
		}
	}
}

func editFixture(id int64, invalid, stale bool, name string) productPage {
	p := productPage{Paths: "/products", Token: "X+&"}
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
	tpl := productViews.Snapshot()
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
			if _, err := editor.Render(tpl, editorView{}, &p); err != nil {
				b.Fatal(err)
			}
		}
	})
}
