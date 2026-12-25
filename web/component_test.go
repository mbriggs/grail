package web_test

import (
	"html/template"
	"strings"
	"testing"
	"testing/fstest"

	"github.com/mbriggs/grail/helper"
	"github.com/mbriggs/grail/web"
)

// A component library in the style of a design system. A list row has four slots
// and nested link options. A combobox has its own template with a partial.
type library struct{}

type listRow struct{ Leading, Title, Meta, Trailing helper.Slot }

type rowOptions struct {
	Href string
	Link helper.Attrs
	helper.Attrs
}

func (library) ListRowBlock(o rowOptions, block func(*listRow) (template.HTML, error)) (template.HTML, error) {
	row := &listRow{}
	if _, err := block(row); err != nil {
		return "", err
	}
	var body template.HTML
	for _, part := range []struct {
		slot  helper.Slot
		class string
	}{{row.Leading, "leading"}, {row.Title, "title"}, {row.Meta, "meta"}, {row.Trailing, "trailing"}} {
		html, err := part.slot.Element("div", helper.Attrs{Class: part.class})
		if err != nil {
			return "", err
		}
		body += html
	}
	body, err := helper.Base{}.LinkTo(body, o.Href, helper.LinkOptions{Attrs: o.Link.WithDefaults(helper.Attrs{Class: "link"})})
	if err != nil {
		return "", err
	}
	return helper.Element("li", body, o.WithDefaults(helper.Attrs{Class: "row"}))
}

type choice struct{ Label, Value string }

type combobox struct {
	Name, Label, Value string
	Choices            []choice
}

const comboboxView web.View[library, combobox] = "combobox"

var libraryFiles = fstest.MapFS{
	"combobox.html.grail": {Data: []byte(`{{ ContentTag("label", data.Label, attrs: {for: data.Name}) }}<select id="{{ data.Name }}">{% for c in data.Choices %}{% render "choice", c %}{% end %}</select>`)},
	"_choice.html.grail":  {Data: []byte(`<option value="{{ data.Value }}">{{ data.Label }}</option>`)},
}

func (library) Combobox(name, label string, choices []choice) (template.HTML, error) {
	return comboboxView.Render(loadedLibrary, library{}, combobox{Name: name, Label: label, Choices: choices})
}

var loadedLibrary = func() *web.ViewSnapshot {
	set, err := web.LoadViews(libraryFiles, comboboxView)
	if err != nil {
		panic(err)
	}
	return set.Snapshot()
}()

func TestComponentLibrary(t *testing.T) {
	t.Parallel()
	page := web.View[library, []choice]("page")
	src := `{% for c in data %}{% ListRow(href: c.Value, id: "r", link: {class: "wide", aria: {label: c.Label}}) do |row| %}
	{% row.Title do %}{{ c.Label }}{% end %}
	{% row.Trailing(class: "muted") do %}{{ Combobox("size", "Size", data) }}{% end %}
{% end %}{% end %}`
	set, err := web.LoadViews(fstest.MapFS{"page.html.grail": {Data: []byte(src)}}, page)
	if err != nil {
		t.Fatal(err)
	}
	got, err := page.Render(set.Snapshot(), library{}, []choice{{"<Tea>", "/tea"}})
	want := `<li id="r" class="row"><a href="/tea" class="link wide" aria-label="&lt;Tea&gt;"><div class="title">&lt;Tea&gt;</div>` +
		`<div class="trailing muted"><label for="size">Size</label><select id="size"><option value="/tea">&lt;Tea&gt;</option></select></div></a></li>`
	if err != nil || string(got) != want {
		t.Fatalf("got  %s, %v\nwant %s", got, err, want)
	}
	// A mistake in a library's partial stops the library from loading.
	broken := fstest.MapFS{"combobox.html.grail": libraryFiles["combobox.html.grail"], "_choice.html.grail": {Data: []byte("{{ data.Nmae }}")}}
	if _, err := web.LoadViews(broken, comboboxView); err == nil || !strings.Contains(err.Error(), "Nmae") {
		t.Fatal(err)
	}
}
