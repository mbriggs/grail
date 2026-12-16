package web_test

import (
	"io"
	"os"
	"testing/fstest"

	"github.com/mbriggs/grail/web"
)

func testView[D any](source string) func(io.Writer, D) error {
	entry := web.View[struct{}, D]("test.html.grail")
	views, err := web.LoadViews(fstest.MapFS{string(entry): {Data: []byte(source)}}, entry)
	if err != nil {
		panic(err)
	}
	return func(w io.Writer, data D) error { return entry.Execute(w, views.Snapshot(), struct{}{}, data) }
}

var tokenField = testView[string](`<input type="hidden" name="authenticity_token" value="{{ data }}">`)

// Exercise the exact controls installed in a generated shop.
var controlsView = func() func(io.Writer, formData) error {
	source, err := os.ReadFile("../cmd/grail/scaffold/fields.html.tmpl")
	if err != nil {
		panic(err)
	}
	return testView[formData](`{% if data.Edit %}<input type="hidden" name="_method" value="PATCH">{% end %}` + string(source))
}()

type formData struct {
	Edit    bool
	Summary []string
	Fields  []web.Field
}

func renderFields[T any](w io.Writer, f web.Form[T], standalone bool) error {
	return controlsView(w, formData{standalone && f.ID != 0, f.Summary, f.Fields})
}
