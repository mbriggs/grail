package web

import (
	"fmt"
	"html/template"
	"net/url"
	"reflect"
	"strings"
	"testing"

	"grail/examples/store/inventory"
	"grail/internal/testcases"
	"grail/internal/view"
	"grail/web"
)

// Keep the existing form as an independent byte-for-byte reference while
// the internal renderer is exercised with the same productPage and fields.
const editView = `
<h1>{% if view.Editing() %}Edit product{% else %}New product{% end %}</h1>
{% view.Editor(data.Form) do |form| %}
{{ view.CSRF() }}
{% if view.Versioned() %}<input type="hidden" name="version" value="{{ data.Version }}">{% end %}
{{ view.Fields(form) }}
{% if view.Stale() %}<a href="{{ data.Paths.Edit(form.ID) }}">Reload latest version</a>{% else %}
<div class="actions"><button>{% if view.Editing() %}Save changes{% else %}Create product{% end %}</button>
<a class="button secondary" href="{% if view.Editing() %}{{ data.Paths.Show(form.ID) }}{% else %}{{ data.Paths }}{% end %}">Cancel</a></div>
{% end %}{% end %}`

type editorView struct{ page productPage }
type productEditor = web.Form[inventory.Product]

func (v editorView) Editing() bool { return v.page.Form.ID != 0 }

func (v editorView) Versioned() bool { return v.page.Version != "" }

func (v editorView) Stale() bool { return v.page.Alert != "" }

var panel = template.Must(template.New("panel").Parse(`<form class="panel" action="{{.Action}}" method="post" novalidate>{{.Body}}</form>`))

func (v editorView) Editor(f productEditor, yield func(productEditor) (template.HTML, error)) (template.HTML, error) {
	body, err := yield(f)
	if err != nil {
		return "", err
	}
	return fragment(panel, "panel", struct {
		Action string
		Body   template.HTML
	}{f.Action, body})
}

func (v editorView) CSRF() (template.HTML, error) { return fragment(pages, "csrf", v.page) }

func (v editorView) Fields(f productEditor) (template.HTML, error) {
	return fragment(pages, "fields", f)
}

func fragment(t *template.Template, name string, data any) (template.HTML, error) {
	var b strings.Builder
	err := t.ExecuteTemplate(&b, name, data)
	return template.HTML(b.String()), err
}

func TestEditorBlock(t *testing.T) {
	tpl, err := view.Compile("edit", editView, reflect.TypeFor[productPage](), reflect.TypeFor[editorView]())
	if err != nil {
		t.Fatal(err)
	}
	run := testcases.Expect(t, 32)
	for _, id := range []int64{0, 7} {
		for _, invalid := range []bool{false, true} {
			for _, stale := range []bool{false, true} {
				for _, name := range []string{"Tea", "café + tea \" &'< >\x00", "", "🚲"} {
					run(fmt.Sprintf("%d/%t/%t/%q", id, invalid, stale, name), func(t *testing.T) {
						p := editFixture(id, invalid, stale, name)
						want, err := fragment(pages, "form", p)
						if err != nil {
							t.Fatal(err)
						}
						got, err := tpl.Render(p, editorView{p})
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
	tpl, err := view.Compile("edit", editView, reflect.TypeFor[productPage](), reflect.TypeFor[editorView]())
	if err != nil {
		b.Fatal(err)
	}
	b.Run("original", func(b *testing.B) {
		b.ReportAllocs()
		for b.Loop() {
			if _, err := fragment(pages, "form", p); err != nil {
				b.Fatal(err)
			}
		}
	})
	b.Run("block", func(b *testing.B) {
		b.ReportAllocs()
		for b.Loop() {
			if _, err := tpl.Render(p, editorView{p}); err != nil {
				b.Fatal(err)
			}
		}
	})
}
