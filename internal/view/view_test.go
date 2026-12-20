package view

import (
	"errors"
	"fmt"
	"html/template"
	"reflect"
	"strings"
	"testing"
)

type item struct{ Name string }
type helper struct{ calls int }

var errFailed = errors.New("failed")

func (h *helper) Guard(show bool, yield func() (template.HTML, error)) (template.HTML, error) {
	h.calls++
	if !show {
		return "", nil
	}
	return yield()
}

func (h *helper) Each(yield func(item, string) (template.HTML, error)) (template.HTML, error) {
	var out template.HTML
	for _, s := range []string{"a", "b"} {
		html, err := yield(item{s}, s)
		if err != nil {
			return "", err
		}
		out += html
	}
	return out, nil
}

func (i item) Label(s string) string { return i.Name + s }

func (h *helper) Fail() (string, error) { return "", errFailed }

func (h *helper) Ignore(yield func() (template.HTML, error)) (template.HTML, error) {
	_, _ = yield()
	_, _ = yield()
	return "ignored", nil
}

func (h *helper) Bad(yield func(string)) (template.HTML, error) { return "", nil }

func (h *helper) Wrap(yield func(string) (template.HTML, error)) (template.HTML, error) {
	return yield("<foo>")
}

func build(src string) (*Template, error) {
	return Compile("test", src, reflect.TypeFor[bool](), reflect.TypeFor[*helper]())
}

func TestBlocks(t *testing.T) {
	tpl, err := build(`{% view.Guard(data) do %}{% view.Each() do |row, label| %}{% view.Wrap() do |x| %}{{ row.Label(label) }}{{ x }}{{ data }}{% end %}{% end %}{% end %}`)
	if err != nil {
		t.Fatal(err)
	}
	for i := range 50 {
		t.Run(fmt.Sprint(i), func(t *testing.T) {
			t.Parallel()
			h := &helper{}
			got, err := tpl.Render(i%2 == 0, h)
			var want template.HTML
			if i%2 == 0 {
				want = "aa&lt;foo&gt;truebb&lt;foo&gt;true"
			}
			if err != nil || h.calls != 1 || got != want {
				t.Fatal(got, h.calls, err)
			}
		})
	}
}

func TestFailures(t *testing.T) {
	for _, src := range []string{`before{% view.Ignore() do %}{{ view.Fail() }}{% end %}`, `{% view.Each() do |row, label| %}{{ view.Fail() }}{% end %}`} {
		tpl, err := build(src)
		if err != nil {
			t.Fatal(err)
		}
		if got, err := tpl.Render(true, &helper{}); got != "" || !errors.Is(err, errFailed) {
			t.Fatal(got, err)
		}
	}
}

func TestInvalid(t *testing.T) {
	for _, bad := range []string{
		`{% view.Guard(data) do %}`, `{% end %}`, `{% else %}`, `{{`, `{{ data.Unknown }}`, `{{ view.calls }}`,
		`{% view.Each() do |x| %}{% end %}`, `{% view.Each() do |x,x| %}{% end %}`, `{% view.Each() do |data,y| %}{% end %}`,
		`{% view.Each() do |row,i| %}{{ row.Label(data) }}{% end %}`, `{% view.Each() do |row,i| %}{% end %}{{ row }}`,
		`{% view.Guard("bad") do %}{% end %}`, `{% view.Guard() do %}{% end %}`, `{% view.Bad() do |a| %}{% end %}`, `{% view.Wrap() do |view| %}{% end %}`,
		`{% if view %}{% end %}`, `{% view.Missing() do %}{% end %}`, `{{ row }}`, `{{ view.Fail( }}`, `{{ data + data }}`,
	} {
		if _, err := build("prefix\n" + bad); err == nil || !strings.Contains(err.Error(), "test:2:") {
			t.Errorf("%s: %v", bad, err)
		}
	}
}

func TestBlockContext(t *testing.T) {
	const block = `{% view.Guard(data) do %}text{% end %}`
	for _, where := range []string{`<a title="%s">`, `<a href="%s">`, `<script>%s</script>`, `<style>%s</style>`, `<!-- %s -->`, `<textarea>%s</textarea>`, `<div %s>`} {
		if _, err := build(fmt.Sprintf(where, block)); err == nil {
			t.Error(where)
		}
	}
	tpl, err := build(`{% if data %}` + block + `{% else %}no{% end %}`)
	if err != nil {
		t.Fatal(err)
	}
	if got, err := tpl.Render(true, &helper{}); err != nil || got != "text" {
		t.Fatal(got, err)
	}
	if _, err := tpl.Render("bad", nil); err == nil {
		t.Fatal("wrong data type accepted")
	}
}

func (h *helper) Check(value any, yield func(string) (template.HTML, error)) (template.HTML, error) {
	if value != nil {
		return "", errFailed
	}
	return yield("javascript:<bad>")
}

func TestBodyEscaping(t *testing.T) {
	type input struct{ Value any }
	tpl, err := Compile("link", `{% view.Check(data.Value) do |url| %}<a href="{{ url }}">{{ url }}</a>{% end %}`, reflect.TypeFor[input](), reflect.TypeFor[*helper]())
	if err != nil {
		t.Fatal(err)
	}
	if got, err := tpl.Render(input{}, &helper{}); err != nil || got != `<a href="#ZgotmplZ">javascript:&lt;bad&gt;</a>` {
		t.Fatal(got, err)
	}
	if got, err := tpl.Render(input{true}, &helper{}); !errors.Is(err, errFailed) || got != "" {
		t.Fatal(got, err)
	}
}

func TestStandalone(t *testing.T) {
	typ := reflect.TypeFor[string]()
	if _, err := Compile("shared", "{{ view.Viewer }}", typ, nil); err == nil {
		t.Fatal("accepted a missing receiver")
	}
	tpl, err := Compile("shared", `{{ "}}" }}{{ data }}`, typ, nil)
	if err != nil {
		t.Fatal(err)
	}
	if got, err := tpl.Render("<h1>", nil); err != nil || got != "}}&lt;h1&gt;" {
		t.Fatal(got, err)
	}
}
