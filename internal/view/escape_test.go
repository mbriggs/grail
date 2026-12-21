package view

import (
	"html/template"
	"net/url"
	"reflect"
	"strings"
	"testing"

	"github.com/mbriggs/grail/internal/testcases"
	"golang.org/x/net/html"
	"golang.org/x/net/html/atom"
)

type escapeHelper struct {
	value string
	calls int
}

func (h *escapeHelper) Value() string {
	h.calls++
	return h.value
}

func (h *escapeHelper) Wrap(yield func(string) (template.HTML, error)) (template.HTML, error) {
	h.calls++
	return yield(h.value)
}

const escapePage Entry[*escapeHelper, string] = "items/show.html.grail"

// Mutate the source on both sides of the yield boundary. This receiver
// has no side effects outside the render and invokes each body only once.
func FuzzViewSource(f *testing.F) {
	f.Add(`{% render "row", data do %}{{ view.Value() }}{% end %}`, `<a href="{% yield %}">{{ data }}</a>`)
	f.Add(`{% render "row", data %}`, `{% view.Wrap() do |x| %}{{ x }}{% end %}`)
	f.Add(`{% view.Wrap() do |x| %}{{ x }}{% end %}`, "")
	f.Add(`{% if data == "}}" %}{{ data }}{% end %}`, "")
	f.Fuzz(func(t *testing.T, page, row string) {
		if len(page)+len(row) > 4096 {
			return
		}
		set, err := Load(partialFiles(page, row), escapePage)
		if err != nil {
			return
		}
		h := &escapeHelper{value: "<&>"}
		snapshot := set.Snapshot()
		body, err := escapePage.Render(snapshot, h, "x")
		if err != nil {
			t.Fatalf("accepted source failed: %v", err)
		}
		again := &escapeHelper{value: h.value}
		if got, err := escapePage.Render(snapshot, again, "x"); err != nil || got != body || h.calls != again.calls {
			t.Fatalf("second render %q (%d calls), %v; first %q (%d calls)", got, again.calls, err, body, h.calls)
		}
	})
}

// Keep the grammar valid while varying the order and repetition of HTML
// contexts. The oracle has no callbacks, partials or translated expressions.
func FuzzBlockEscaping(f *testing.F) {
	contexts := []string{
		`<p>@</p>`, `<a title="@">link</a>`, `<a href="@">go</a>`,
		`<script>const x=@;</script>`, `<style>p{color:@}</style>`,
		`<textarea>@</textarea>`, `<template><div data-x="@">@</div></template>`,
	}
	for _, value := range []string{"javascript:alert(1)", `"></style><script>`, "\xff\x00", "red", "/a?b&c"} {
		f.Add([]byte{0, 1, 2, 3, 4, 5, 6}, value)
	}
	f.Fuzz(func(t *testing.T, order []byte, value string) {
		if len(order) == 0 || len(order) > 12 || len(value) > 4096 {
			return
		}
		var body strings.Builder
		for _, index := range order {
			body.WriteString(contexts[int(index)%len(contexts)])
		}
		oracle := template.Must(template.New("plain").Parse(strings.ReplaceAll(body.String(), "@", "{{.}}")))
		var want strings.Builder
		if err := oracle.Execute(&want, value); err != nil {
			t.Fatal(err)
		}
		row := `{% view.Wrap() do |label| %}` + strings.ReplaceAll(body.String(), "@", "{{ label }}") + `{% end %}`
		set, err := Load(partialFiles(`{% render "row", data %}`, row), escapePage)
		if err != nil {
			t.Fatal(err)
		}
		h := &escapeHelper{value: value}
		got, err := escapePage.Render(set.Snapshot(), h, "")
		if err != nil || string(got) != want.String() || h.calls != 1 {
			t.Fatalf("got %q (%d calls), %v; want %q", got, h.calls, err, want.String())
		}
	})
}

func TestPartialLiteralActionBoundary(t *testing.T) {
	_, err := Load(partialFiles(`{% render "row", data %}{print "injected"}}`, `{`), escapePage)
	if err == nil || !strings.Contains(err.Error(), "crosses a source boundary") {
		t.Fatalf("got %v", err)
	}
	set, err := Load(partialFiles(`{% render "row", data %}safe`, `{`), escapePage)
	if err != nil {
		t.Fatal(err)
	}
	got, err := escapePage.Render(set.Snapshot(), &escapeHelper{}, "")
	if err != nil || string(got) != "{safe" {
		t.Fatalf("got %q, %v", got, err)
	}
}

func TestMXSSEscaping(t *testing.T) {
	tpl, err := Compile("mxss", `<div title="{{ data }}">{{ data }}<a href="{{ data }}">link</a></div>`, reflect.TypeFor[string](), nil)
	if err != nil {
		t.Fatal(err)
	}
	testcases.Corpus(t, "../../richtext/testdata/mxss/*.html", 64<<10, func(t *testing.T, raw []byte) {
		got, renderErr := tpl.Render(string(raw), nil)
		if renderErr != nil {
			t.Fatal(renderErr)
		}
		parent := &html.Node{Type: html.ElementNode, Data: "section", DataAtom: atom.Section}
		nodes, parseErr := html.ParseFragment(strings.NewReader(string(got)), parent)
		if parseErr != nil {
			t.Fatal(parseErr)
		}
		for _, n := range nodes {
			parent.AppendChild(n)
		}
		var tags []string
		for n := range parent.Descendants() {
			if n.Type != html.ElementNode {
				continue
			}
			tags = append(tags, n.Data)
			for _, a := range n.Attr {
				if strings.HasPrefix(strings.ToLower(a.Key), "on") {
					t.Fatalf("unsafe attribute %+v in %q", a, got)
				}
				if a.Key == "href" {
					u, parseErr := url.Parse(a.Val)
					scheme := strings.ToLower(u.Scheme)
					if parseErr != nil || scheme == "javascript" || scheme == "vbscript" || scheme == "data" {
						t.Fatalf("unsafe href %+v in %q", a, got)
					}
				}
			}
		}
		if strings.Join(tags, ",") != "div,a" {
			t.Fatalf("escaped output spawned unexpected elements %v in %q", tags, got)
		}
	})
}
