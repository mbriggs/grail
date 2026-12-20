package view

import (
	"strings"
	"testing"
	"testing/fstest"
)

func resolveHTML(t *testing.T) string {
	t.Helper()
	const show Entry[struct{}, string] = "products/show.html.grail"
	files := fstest.MapFS{
		"products/show.html.grail":       {Data: []byte(`{% render "card", data %}`)},
		"products/_card.html.grail":      {Data: []byte(`<b>{{ data }}</b>`)},
		"layouts/application.html.grail": {Data: []byte(`<main>{{ data }}</main>`)},
	}
	for _, base := range []string{"products/show", "products/_card", "layouts/application"} {
		for _, suffix := range []string{".view", ".html.jinja", ".text.grail", ".grail"} {
			files[base+suffix] = &fstest.MapFile{Data: []byte("wrong file")}
		}
	}
	binding := WithLayout(show, ".", func(lookup func(string) error) (string, error) {
		return "layouts/application", lookup("layouts/application")
	})
	set, err := Load(files, binding)
	if err != nil {
		t.Fatal(err)
	}
	old := set.Snapshot()
	for _, name := range []string{string(show), "products/_card.html.grail", "layouts/application.html.grail"} {
		original := files[name]
		delete(files, name)
		if reloadErr := set.Reload(files); reloadErr == nil || !strings.Contains(reloadErr.Error(), name) || set.Snapshot() != old {
			t.Fatalf("missing %q replaced the working page or selected a fallback: %v", name, reloadErr)
		}
		files[name] = original
	}
	got, err := show.Render(set.Snapshot(), struct{}{}, "Milk & tea")
	if err != nil {
		t.Fatal(err)
	}
	return string(got)
}

func TestHTMLResolution(t *testing.T) {
	if got := resolveHTML(t); got != "<main><b>Milk &amp; tea</b></main>" {
		t.Fatal(got)
	}
}

func TestRailsHTMLResolution(t *testing.T) {
	const ruby = `
require "action_view"
require "action_view/testing/resolvers"
fixtures = ActionView::FixtureResolver.new(
  "products/show.html.erb" => '<%= render partial: "products/card", locals: { label: label } %>',
  "products/_card.html.erb" => '<b><%= label %></b>',
  "layouts/application.html.erb" => '<main><%= yield %></main>',
  "products/show.text.erb" => "text page",
  "products/_card.text.erb" => "text card",
  "layouts/application.text.erb" => "text layout"
)
view = ActionView::Base.with_empty_template_cache.with_view_paths([fixtures])
print view.render(template: "products/show", layout: "layouts/application", formats: [:html], locals: { label: "Milk & tea" })
`
	want := actionView(t, ruby)
	if got := resolveHTML(t); got != want {
		t.Fatalf("Grail %q, Rails %q", got, want)
	}
}

func TestHTMLBindingRejectsOtherHandlers(t *testing.T) {
	if _, err := Load(nil, Entry[struct{}, string]("show.html.grail")); err == nil {
		t.Fatal("accepted nil filesystem")
	}
	for _, binding := range []Binding{Page{}, (*Page)(nil)} {
		if _, err := Load(fstest.MapFS{}, binding); err == nil {
			t.Fatal("accepted invalid page")
		}
	}
	for _, name := range []string{"products/show.view", "products/show.html.jinja", "products/show.text.grail", "products/show.grail", "../show.html.grail"} {
		files := fstest.MapFS{name: {Data: []byte("wrong format")}}
		if _, err := Load(files, Entry[struct{}, string](name)); err == nil || !strings.Contains(err.Error(), "expected a view path ending in .html.grail") {
			t.Errorf("%q: %v", name, err)
		}
	}
}
