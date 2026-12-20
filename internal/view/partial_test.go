package view

import (
	"errors"
	"html/template"
	"strings"
	"testing"
	"testing/fstest"
)

func partialFiles(page, part string) fstest.MapFS {
	return fstest.MapFS{
		"items/show.html.grail": {Data: []byte(page)},
		"items/_row.html.grail": {Data: []byte(part)},
	}
}

const listPage Entry[*helper, catalog] = "items/show.html.grail"

func (h *helper) Title(g group) string {
	h.calls++
	return g.Name
}

func renderPartialScope(t *testing.T) template.HTML {
	t.Helper()
	files := partialFiles(
		`{% for g in data.Groups %}{% render "row", view.Title(g) do %}{% for i in g.Items %}{% render "shared/label", i.Label(g.Name) %}{% end %}{% end %}{% end %}`,
		`<section title="{{ data }}">{% if data != "" %}{% yield %}{% end %}{{ data }}</section>`)
	files["shared/_label.html.grail"] = &fstest.MapFile{Data: []byte(`{% view.Wrap() do |label| %}{{ data }}{{ label }}{% end %}`)}
	set, err := Load(files, listPage)
	if err != nil {
		t.Fatal(err)
	}
	h := &helper{}
	data := catalog{Groups: []group{{"A&", []item{{"x"}, {"y"}}}, {"", []item{{"hidden"}}}}}
	got, err := listPage.Render(set.Snapshot(), h, data)
	if err != nil || h.calls != 2 {
		t.Fatal(err, h.calls)
	}
	return got
}

func TestPartialScope(t *testing.T) {
	const want = `<section title="A&amp;">xA&amp;&lt;foo&gt;yA&amp;&lt;foo&gt;A&amp;</section><section title=""></section>`
	if got := renderPartialScope(t); got != want {
		t.Fatal(got)
	}
}

func renderWithoutInput(t *testing.T) template.HTML {
	t.Helper()
	files := partialFiles(
		`{% for g in data.Groups %}{% render "row" do %}{{ view.Title(g) }}{% end %}{% end %}`,
		`{% render "icon" %}<b>{% yield %}</b>`)
	files["items/_icon.html.grail"] = &fstest.MapFile{Data: []byte(`<i></i>`)}
	set, err := Load(files, listPage)
	if err != nil {
		t.Fatal(err)
	}
	got, err := listPage.Render(set.Snapshot(), &helper{}, catalog{Groups: []group{{Name: "<A>"}}})
	if err != nil {
		t.Fatal(err)
	}
	return got
}

func TestPartialWithoutInput(t *testing.T) {
	if got := renderWithoutInput(t); got != "<i></i><b>&lt;A&gt;</b>" {
		t.Fatal(got)
	}
}

func TestPartialValidation(t *testing.T) {
	const use = `{% for g in data.Groups %}{% render "row", g %}{% end %}`
	const wrap = `{% render "row", data do %}inside{% end %}`
	for _, tc := range []struct{ page, part, problem string }{
		{`{% render "row" %}`, `{{ data }}`, "unknown name data"},
		{`{% render "row", %}`, "", "expected partial input"},
		{`{% render "row" %}`, `{% render "row" %}`, "recursive partial"},
		{use, `{{ g.Name }}`, "unknown name g"},
		{use, `{{ data.Show }}`, "unknown field Show"},
		{use, `{{ view.Title(data.Name) }}`, "expects"},
		{use, `{% render "row", data %}`, "recursive partial"},
		{use, `{% render "missing", data %}`, "_missing.html.grail"},
		{use, `{% yield %}`, "unexpected yield"},
		{wrap, "empty", "missing yield"},
		{wrap, `{% yield %}{% yield %}`, "unexpected yield"},
		{wrap, `{% view.Wrap() do |v| %}{% yield %}{% end %}`, "cross a helper block"},
		{`{% render "row", data do %}{{ missing }}{% end %}`, `{% yield %}`, "show.html.grail:"},
		{`{% render data, data %}`, "", "literal partial"},
		{`{% render 'x', data %}`, "", "literal partial"},
		{`{% render "../other", data %}`, "", "literal partial"},
		{`{% render "row", data do %}`, `{% yield %}`, "missing end"},
		{`<a title="{% render "row", data %}">`, `{% view.Wrap() do |x| %}{{ x }}{% end %}`, "block requires"},
	} {
		if _, err := Load(partialFiles(tc.page, tc.part), listPage); err == nil || !strings.Contains(err.Error(), tc.problem) {
			t.Errorf("%s with %s: %v, want %s", tc.page, tc.part, err, tc.problem)
		}
	}
}

func TestPartialReload(t *testing.T) {
	const page Entry[*helper, string] = "items/show.html.grail"
	files := partialFiles(`prefix{% render "row", data %}`, `{{ data }}`)
	set, err := Load(files, page)
	if err != nil {
		t.Fatal(err)
	}
	old := set.Snapshot()
	row := files["items/_row.html.grail"]
	row.Data = []byte("new\n  {{ data.Missing }}")
	if err := set.Reload(files); err == nil || !strings.Contains(err.Error(), "items/_row.html.grail:2:3") || old != set.Snapshot() {
		t.Fatal(err)
	}
	row.Data = []byte(`before{{ view.Fail() }}`)
	if err := set.Reload(files); err != nil {
		t.Fatal(err)
	}
	if got, err := page.Render(old, &helper{}, "old"); err != nil || got != "prefixold" {
		t.Fatal(got, err)
	}
	if got, err := page.Render(set.Snapshot(), &helper{}, "new"); !errors.Is(err, errFailed) || got != "" {
		t.Fatal(got, err)
	}
}

func FuzzPartialEscaping(f *testing.F) {
	const page Entry[struct{}, string] = "items/show.html.grail"
	files := partialFiles(`{% render "row", data do %}{% render "text", data %}{% end %}`,
		`<template><a href="{% yield %}" title="{% render "text", data %}">{{ data }}</a><script>const msg={{ data }};</script><textarea>{{ data }}</textarea></template>`)
	files["items/_text.html.grail"] = &fstest.MapFile{Data: []byte(`{{ data }}`)}
	set, err := Load(files, page)
	if err != nil {
		f.Fatal(err)
	}
	oracle := template.Must(template.New("plain").Parse(`<template><a href="{{.}}" title="{{.}}">{{.}}</a><script>const msg={{.}};</script><textarea>{{.}}</textarea></template>`))
	for _, s := range []string{"", "javascript:alert(1)", `'"></textarea></template><script>`, "/a?b&c", "\xff\x00"} {
		f.Add(s)
	}
	f.Fuzz(func(t *testing.T, input string) {
		var want strings.Builder
		if err := oracle.Execute(&want, input); err != nil {
			t.Fatal(err)
		}
		got, err := page.Render(set.Snapshot(), struct{}{}, input)
		if err != nil || string(got) != want.String() {
			t.Fatalf("%q: %v, got %q want %q", input, err, got, want.String())
		}
	})
}

func TestPartialEscapeLocations(t *testing.T) {
	const page Entry[*helper, bool] = "items/show.html.grail"
	const use = `{% render "row", data %}`
	const branch = `{% if data %}<a href="{% end %}`
	for _, tc := range []struct{ caller, row, location string }{
		{use, "row\nπ " + branch, "items/_row.html.grail:2:3"},
		{"line\n" + `{% render "row", data do %}` + "\n  " + branch + `{% end %}`, "row\n{% yield %}", "items/show.html.grail:3:3"},
		{use, "{% view.Guard(data) do %}\n " + branch + "{% end %}", "items/_row.html.grail:2:2"},
		{use, "row\n<script>{% view.Guard(data) do %}x{% end %}</script>", "items/_row.html.grail:2:9"},
	} {
		if _, err := Load(partialFiles(tc.caller, tc.row), page); err == nil || !strings.Contains(err.Error(), tc.location+":") {
			t.Errorf("want %s for %q, got %v", tc.location, tc.row, err)
		}
	}
}

// A broken helper in a branch that has never rendered must still point
// to the partial and leave the last good revision usable.
func TestPartialHelperDiagnostics(t *testing.T) {
	const page Entry[*helper, group] = "items/show.html.grail"
	const call = "view.Title(data)"
	const source = "{% if data.Name != \"\" %}\n\t{{ " + call + " }}{% end %}"
	files := partialFiles(`{% render "row", data %}`, source)
	set, err := Load(files, page)
	if err != nil {
		t.Fatal(err)
	}
	before := set.Snapshot()
	for _, tc := range []struct{ expr, problem string }{
		{"view.Heading(data)", "Heading"},
		{"view.Title(data.Missing)", "Missing"},
		{"view.Title(data.Name)", "Title argument 1 expects view.group, got string"},
		{"view.Title()", "wrong argument count for Title"},
	} {
		files["items/_row.html.grail"].Data = []byte(strings.Replace(source, call, tc.expr, 1))
		err := set.Reload(files)
		if err == nil || !strings.Contains(err.Error(), "items/_row.html.grail:2:2:") || !strings.Contains(err.Error(), tc.problem) || set.Snapshot() != before {
			t.Errorf("%s: expected rejection at the helper call, got %v", tc.expr, err)
		}
	}
	if got, err := page.Render(set.Snapshot(), &helper{}, group{Name: "A&B"}); err != nil || got != "\n\tA&amp;B" {
		t.Fatal(got, err)
	}
}
