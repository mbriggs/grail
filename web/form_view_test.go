package web_test

import (
	"html/template"
	"io"
	"io/fs"
	"os"
	"strings"
	"testing"
	"testing/fstest"

	"github.com/mbriggs/grail/web"
)

func testView[D any](source string, partials ...string) func(io.Writer, D) error {
	entry := web.View[struct{}, D]("test.html.grail")
	files := fstest.MapFS{string(entry): {Data: []byte(source)}}
	for _, name := range partials {
		data, err := fs.ReadFile(os.DirFS("../cmd/grail/scaffold"), name+".html.tmpl")
		if err != nil {
			panic(err)
		}
		files["shared/_"+name+".html.grail"] = &fstest.MapFile{Data: data}
	}
	views, err := web.LoadViews(files, entry)
	if err != nil {
		panic(err)
	}
	return func(w io.Writer, data D) error { return entry.Execute(w, views.Snapshot(), struct{}{}, data) }
}

var tokenField = testView[string](`<input type="hidden" name="authenticity_token" value="{{ data }}">`)

// Exercise the exact controls installed in a generated shop.
var controlsView = testView[formData](`{% if data.Edit %}<input type="hidden" name="_method" value="PATCH">{% end %}{% render "shared/fields", data %}`, "fields", "field", "errors")

type formData struct {
	Summary []string
	Fields  []web.Field
	Edit    bool
}

func renderFields[T any](w io.Writer, f web.Form[T], standalone bool) error {
	return controlsView(w, formData{Edit: standalone && f.ID != 0, Summary: f.Summary, Fields: f.Fields})
}

func TestFieldControl(t *testing.T) {
	grail := testView[web.Field](`{{ data.Control() }}`)
	standard := template.Must(template.New("field").Parse(`{{.Control}}`))
	for _, kind := range []string{"text", "integer", "date", "email", "checkbox", "textarea", `text" autofocus`} {
		f := web.Field{
			Kind: kind, ID: `a"b`, Name: "name&more", Value: "</textarea><b>Tea</b>",
			Error: "required", Checked: true,
		}
		var got, want strings.Builder
		if err := grail(&got, f); err != nil {
			t.Fatal(err)
		}
		if err := standard.Execute(&want, f); err != nil {
			t.Fatal(err)
		}
		markup := got.String()
		if markup != want.String() || strings.Contains(markup, "autofocus") {
			t.Errorf("%s: %q, expected %q", kind, markup, want.String())
		}
		for _, part := range []string{`id="a&#34;b"`, `name="name&amp;more"`, `aria-describedby="a&#34;b-error"`, "&lt;/textarea&gt;&lt;b&gt;Tea&lt;/b&gt;"} {
			if !strings.Contains(markup, part) {
				t.Errorf("%s: missing %q in %s", kind, part, markup)
			}
		}
	}
}

func BenchmarkFormFields(b *testing.B) {
	for _, message := range []string{"", "Try again"} {
		b.Run("error="+message, func(b *testing.B) {
			f := web.NewForm[struct{}]("item", "/items", 7, nil)
			for _, kind := range []string{"text", "integer", "email", "date", "checkbox", "textarea"} {
				f.Fields = append(f.Fields, web.Field{
					Kind: kind, ID: "item-" + kind, Name: "item[" + kind + "]", Label: kind,
					Value: "Tea & coffee", Checked: true, Error: message,
				})
			}
			b.ReportAllocs()
			for b.Loop() {
				if err := renderFields(io.Discard, f, true); err != nil {
					b.Fatal(err)
				}
			}
		})
	}
}
