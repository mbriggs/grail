package view

import (
	"errors"
	"io/fs"
	"strings"
	"testing"
	"testing/fstest"
)

func cardSource(path, source string) (string, error) {
	return strings.ReplaceAll(source, "[[label]]", "{{ data }}"), nil
}

func renderCard(t *testing.T) string {
	t.Helper()
	const show Entry[struct{}, string] = "products/show.html.grail"
	files := fstest.MapFS{
		"products/show.html.card":       {Data: []byte(`{% render "row", data %}`)},
		"products/show.text.grail":      {Data: []byte("wrong format")},
		"products/_row.html.grail":      {Data: []byte(`{% render "card", data %}`)},
		"products/_row.html.card":       {Data: []byte("wrong handler")},
		"products/_card.html.card":      {Data: []byte(`<b title="[[label]]">[[label]]</b>`)},
		"products/_card.html.other":     {Data: []byte("second handler")},
		"layouts/application.html.card": {Data: []byte("<main>[[label]]</main>")},
	}
	binding := WithLayout(show, ".", func(lookup func(string) error) (string, error) {
		return "layouts/application", lookup("layouts/application")
	})
	set, err := Load(files, binding, Handler{".html.card", cardSource}, Handler{".html.other", cardSource})
	if err != nil {
		t.Fatal(err)
	}
	got, err := show.Render(set.Snapshot(), struct{}{}, "Milk & <tea>")
	if err != nil {
		t.Fatal(err)
	}
	return string(got)
}

func TestViewHandler(t *testing.T) {
	if got := renderCard(t); got != `<main><b title="Milk &amp; &lt;tea&gt;">Milk &amp; &lt;tea&gt;</b></main>` {
		t.Fatal(got)
	}
}

func TestRailsViewHandler(t *testing.T) {
	const ruby = `
require "action_view"
require "action_view/testing/resolvers"
handler = ->(template, source) { ActionView::Template::Handlers::ERB.call(template, source.gsub("[[label]]", "<%= label %>")) }
ActionView::Template.register_template_handler :card, handler
ActionView::Template.register_template_handler :other, handler
fixtures = ActionView::FixtureResolver.new(
 "products/show.html.card" => '<%= render partial: "products/row", locals: { label: label } %>',
 "products/show.text.erb" => "wrong format",
 "products/_row.html.erb" => '<%= render partial: "products/card", locals: { label: label } %>',
 "products/_row.html.card" => "wrong handler",
 "products/_card.html.card" => '<b title="[[label]]">[[label]]</b>',
 "products/_card.html.other" => "second handler",
 "layouts/application.html.card" => "<main><%= yield %></main>"
)
view = ActionView::Base.with_empty_template_cache.with_view_paths([fixtures])
print view.render(template: "products/show", layout: "layouts/application", formats: [:html], locals: {label: "Milk & <tea>"})
`
	if want, got := actionView(t, ruby), renderCard(t); want != got {
		t.Fatalf("Rails %q, Grail %q", want, got)
	}
}

type cardHelper struct{}

func TestHandlerReload(t *testing.T) {
	t.Run("binding failure before first read", func(t *testing.T) {
		const path = "card.html.grail"
		files := fstest.MapFS{path: {Data: []byte("first")}}
		f := Fragment[cardHelper, string]{Entry: path, Revision: "1"}
		set, err := LoadDevelopment(files, func(err error) { t.Error(err) }, f)
		if err != nil {
			t.Fatal(err)
		}
		old := set.Snapshot()
		files[path].Data = []byte("second")
		set.entries[0] = Fragment[cardHelper, []string]{Entry: path, Revision: "1"}
		if failure := set.refresh(); failure == nil || !strings.Contains(failure.Error(), "named non-generic type") {
			t.Fatal(failure)
		}
		set.entries[0] = f
		if set.Snapshot() == old {
			t.Fatal("lost edit after binding error")
		}
	})
	const path = "items/_link.html.card"
	files := fstest.MapFS{
		"items/card.html.grail": {Data: []byte(`{% render "link", data %}`)},
		path:                    {Data: []byte(`<a href="[[label]]">go</a>`)},
	}
	f := Fragment[cardHelper, string]{Entry: "items/card.html.grail", Revision: "1"}
	const link Entry[struct{}, string] = "items/_link.html.grail"
	calls := 0
	h := Handler{".html.card", func(name, src string) (string, error) {
		calls++
		if name != path {
			t.Fatal(name)
		}
		return cardSource(name, src)
	}}
	var reports []error
	set, err := LoadDevelopment(files, func(err error) { reports = append(reports, err) }, f, link, h)
	if err != nil {
		t.Fatal(err)
	}
	old := set.Snapshot()
	digest, err := f.Digest(old)
	if err != nil || calls != 1 {
		t.Fatal(err, calls)
	}
	files[path].Data = []byte("new\n{{ data.Missing }}")
	first, second := set.Snapshot(), set.Snapshot()
	if first != old || second != old || len(reports) != 1 || !strings.Contains(reports[0].Error(), path+":2") {
		t.Fatal(reports)
	}
	files[path].Data = []byte("fixed [[label]]")
	fixed := set.Snapshot()
	if next, err := f.Digest(fixed); err != nil || next == digest {
		t.Fatal(next, err, reports)
	}
	files[string(link)] = &fstest.MapFile{Data: []byte("native")}
	native := set.Snapshot()
	delete(files, string(link))
	restored := set.Snapshot()
	if native == fixed || restored == native || restored == fixed || len(reports) != 1 {
		t.Fatal("adding and removing a native file must each publish a new snapshot", reports)
	}
	check := func(snapshot *Snapshot, want string) {
		t.Helper()
		got, err := f.Render(snapshot, cardHelper{}, "javascript:test")
		if err != nil || string(got) != want {
			t.Fatal(got, want, err)
		}
	}
	check(old, `<a href="#ZgotmplZ">go</a>`)
	check(fixed, "fixed javascript:test")
	check(native, "native")
	check(restored, "fixed javascript:test")
}

func TestHandlerRegistration(t *testing.T) {
	h := Handler{".html.card", cardSource}
	for _, bad := range []Handler{h, {".text.card", nil}, {".html.grail", cardSource}, {".json.card", cardSource}, {".html../card", cardSource}, {".html.", cardSource}} {
		if _, err := Load(fstest.MapFS{}, h, bad); err == nil {
			t.Errorf("accepted %q", bad.Suffix)
		}
	}
	const page Entry[struct{}, string] = "shop.html.grail"
	files := fstest.MapFS{"shop.html.card": {Data: []byte("bad")}, "shop.html.other": {Data: []byte("fallback")}}
	if _, err := Load(files, page); err == nil {
		t.Fatal("registration leaked")
	}
	h.Translate = func(string, string) (string, error) { return "", fs.ErrNotExist }
	if _, err := Load(files, h, Handler{".html.other", cardSource}, page); err == nil || errors.Is(err, fs.ErrNotExist) || !strings.Contains(err.Error(), "shop.html.card") {
		t.Fatal(err)
	}
}
