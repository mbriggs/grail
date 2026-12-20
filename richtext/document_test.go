package richtext

import (
	"errors"
	"fmt"
	"html/template"
	"maps"
	"slices"
	"strings"
	"testing"
)

func TestScanMany(t *testing.T) {
	const valid = `<action-text-attachment sgid="valid"></action-text-attachment>`
	const bad = `<action-text-attachment sgid="bad">spoof</action-text-attachment>`
	const missing = `<action-text-attachment></action-text-attachment>`
	calls := map[string]int{}
	verify := func(token string) (string, error) {
		calls[token]++
		if token == "valid" && calls[token] == 1 {
			return "member", nil
		}
		return "member", errors.New("rejected")
	}
	docs, err := ScanMany([]string{"<b>plain</b>", valid + bad + valid, missing + valid + bad}, verify)
	if err != nil || len(docs) != 3 {
		t.Fatal(err, len(docs))
	}
	if !maps.Equal(calls, map[string]int{"valid": 1, "bad": 1}) {
		t.Fatal(calls)
	}
	for i, want := range [][]string{nil, {"member", "", "member"}, {"", "member", ""}} {
		got := docs[i].References()
		if !slices.Equal(got, want) {
			t.Fatal(i, got)
		}
		// The caller can reorder its lookup without changing the document.
		for j := range got {
			got[j] = "other"
		}
	}
	labels := map[string]string{"member": "<Ada>", "other": "wrong", "": "forged"}
	plain, err := docs[0].Display(labels, "?")
	if err != nil || plain.HTML != "<b>plain</b>" || plain.Text != "plain" {
		t.Fatal(plain, err)
	}
	markup, text, err := docs[1].Stored(labels, "&", "#")
	if err != nil || markup != valid+"&amp;"+valid || text != "#&#" {
		t.Fatal(markup, text, err)
	}
	edit, err := docs[2].Editor(labels, "&")
	if err != nil || string(edit.HTML) != "&amp;"+strings.Replace(valid, "></", ">&lt;Ada&gt;</", 1)+"&amp;" {
		t.Fatal(edit, err)
	}
	shown, err := docs[2].Display(labels, "&")
	if err != nil || shown.HTML != "&amp;&lt;Ada&gt;&amp;" || shown.Text != "&<Ada>&" {
		t.Fatal(shown, err)
	}
	revoked, text, err := docs[2].Stored(nil, "?", "#")
	if err != nil || revoked != "???" || text != "???" {
		t.Fatal(revoked, text, err)
	}
	if strings.Contains(fmt.Sprintf("%v %#v", docs[1], docs[1]), "valid") {
		t.Fatal("printed source")
	}
	again, err := ScanMany([]string{valid}, verify)
	if err != nil || calls["valid"] != 2 || !slices.Equal(again[0].References(), []string{""}) {
		t.Fatal("reused verification across scans", err)
	}
}

func TestScanFailure(t *testing.T) {
	if docs, err := ScanMany([]string{"hello"}, nil); err == nil || docs != nil {
		t.Fatal("missing verifier")
	}
	verify := func(string) (string, error) { return "member", nil }
	const private = "private draft"
	broken := strings.Repeat("<div>", 102) + private
	for i := range 3 {
		sources := []string{"a", "b", "c"}
		sources[i] = broken
		docs, err := ScanMany(sources, verify)
		bad, ok := errors.AsType[*ScanError](err)
		if docs != nil || !ok || bad.Index != i || errors.Unwrap(err) == nil || strings.Contains(err.Error(), private) {
			t.Fatalf("source %d: got %v, %v", i, docs, err)
		}
	}
}

func TestStoredIndexRoundTrip(t *testing.T) {
	const slot = `<action-text-attachment sgid="signed"></action-text-attachment>`
	const source = "Hel\n<script>removed</script>lo " + slot
	for _, tc := range []struct {
		label, markup, text string
	}{
		{"Ada", "Hel\nlo " + slot, "Hel\nlo \uFFFC"},
		{"", "Hel\nlo &lt;missing&gt;", "Hel\nlo <missing>"},
	} {
		labels := map[string]string{"member": tc.label}
		input := source
		for range 2 {
			docs, err := ScanMany([]string{input}, func(token string) (string, error) {
				if token != "signed" {
					t.Fatal(token)
				}
				return "member", nil
			})
			if err != nil {
				t.Fatal(err)
			}
			markup, text, err := docs[0].Stored(labels, "<missing>", "\uFFFC")
			if err != nil || markup != tc.markup || text != tc.text {
				t.Fatalf("stored %q indexed %q: %v", markup, text, err)
			}
			input = markup
		}
	}
}

// The HTML tokenizer keeps the first attribute, even when empty.
// Never try a second signature after the browser discarded it.
func TestDuplicateSignature(t *testing.T) {
	for _, first := range []string{"", "bad", "good"} {
		source := `<action-text-attachment sgid="` + first + `" SGID="good"></action-text-attachment>`
		docs, err := ScanMany([]string{source}, func(token string) (string, error) {
			if token != first {
				t.Fatal("retried with discarded attribute")
			}
			if token != "good" {
				return "", errors.New("bad signature")
			}
			return "member", nil
		})
		if err != nil {
			t.Fatal(err)
		}
		if got := docs[0].References(); len(got) != 1 || (got[0] == "member") != (first == "good") {
			t.Fatal(first, got)
		}
	}
}

func TestInlineContext(t *testing.T) {
	const tag = `<action-text-attachment sgid="x"></action-text-attachment>`
	source := `<blockquote><div><a href="https://example.org"><code>` + tag +
		`</code></a></div>` + tag + `</blockquote><pre>` + tag + `</pre>` + tag
	doc, err := Scan(source, func(token string) (string, error) { return token, nil })
	if err != nil {
		t.Fatal(err)
	}
	var seen []Inline
	render := func(ref Inline) (template.HTML, error) {
		seen = append(seen, ref)
		return "", nil
	}
	if _, displayWithErr := doc.DisplayWith(nil, "?", render); displayWithErr != nil || len(seen) != 0 {
		t.Fatal(seen, displayWithErr)
	}
	out, err := doc.DisplayWith(map[string]string{"x": "<file>"}, "?", render)
	want := []Inline{
		{ID: "x", Label: "<file>", InLink: true, InCode: true},
		{ID: "x", Label: "<file>"},
		{ID: "x", Label: "<file>", InCode: true},
		{ID: "x", Label: "<file>"},
	}
	if err != nil || !slices.Equal(seen, want) || strings.Count(string(out.HTML), "&lt;file&gt;") != len(want) {
		t.Fatal(seen, out, err)
	}
}

func TestDisplayWith(t *testing.T) {
	const ref = `<action-text-attachment sgid="x" content="spoof">fake</action-text-attachment>`
	docs, err := ScanMany([]string{ref + ref}, func(string) (string, error) { return "member", nil })
	if err != nil {
		t.Fatal(err)
	}
	doc := docs[0]
	labels := map[string]string{"member": "<&>"}
	calls := 0
	render := func(ref Inline) (template.HTML, error) {
		id, label := ref.ID, ref.Label
		if id != "member" || label != "<&>" {
			t.Fatal(id, label)
		}
		calls++
		if calls == 1 {
			return "<b>trusted</b>", nil
		}
		return "", nil
	}
	out, err := doc.DisplayWith(labels, "?", render)
	if err != nil || out.HTML != "<b>trusted</b>&lt;&amp;&gt;" || out.Text != "<&><&>" {
		t.Fatal(out, err)
	}
	hidden, err := doc.DisplayWith(nil, "<gone>", render)
	if err != nil || calls != 2 || hidden.HTML != "&lt;gone&gt;&lt;gone&gt;" {
		t.Fatal(hidden, calls, err)
	}
	fail := errors.New("render failed")
	out, err = doc.DisplayWith(labels, "?", func(Inline) (template.HTML, error) {
		calls++
		if calls == 3 {
			return "partial", nil
		}
		return "failed", fail
	})
	if !errors.Is(err, fail) || out != (Content{}) {
		t.Fatal("partial output", out, err)
	}
	markup, text, err := doc.Stored(labels, "?", "#")
	if err != nil || text != "##" || strings.Contains(markup, "trusted") {
		t.Fatal(markup, text, err)
	}
}

func TestMissingReferenceText(t *testing.T) {
	const tag = `<action-text-attachment sgid="token"></action-text-attachment>`
	doc, err := Scan(tag+strings.Replace(tag, "token", "invalid", 1), func(token string) (string, error) {
		if token == "token" {
			return "product:1", nil
		}
		return "product:2", errors.New("bad token")
	})
	if err != nil {
		t.Fatal(err)
	}
	missing := doc.WithMissing(func(id string) string {
		if id != "product:1" {
			t.Fatalf("unexpected reference %q", id)
		}
		return "<removed>"
	})
	out, err := missing.Editor(nil, "?")
	if err != nil || out.HTML != "&lt;removed&gt;?" || out.Text != "<removed>?" {
		t.Fatal(out, err)
	}
	out, err = doc.Display(nil, "?")
	if err != nil || out.Text != "??" {
		t.Fatal(out, err)
	}
	out, err = missing.Display(map[string]string{"product:1": "Visible"}, "?")
	if err != nil || out.Text != "Visible?" {
		t.Fatal(out, err)
	}
}

func TestScanEach(t *testing.T) {
	const slot = `<action-text-attachment sgid="valid"></action-text-attachment>`
	broken := slot + strings.Repeat("<div>", 110) + "private"
	calls := 0
	scan := LinkPolicy{LocalPaths: true}.ScanEach([]string{slot, broken, slot, `<a href="/local">ok</a>`}, func(token string) (string, error) {
		calls++
		return token, nil
	})
	for range 2 {
		n := 0
		for doc, err := range scan {
			switch n {
			case 1:
				bad, ok := errors.AsType[*ScanError](err)
				empty, renderErr := doc.Display(nil, "?")
				if !ok || bad.Index != n || renderErr != nil || empty != (Content{}) || len(doc.References()) != 0 {
					t.Fatal(n, bad, empty, renderErr)
				}
			case 3:
				content, renderErr := doc.Display(nil, "?")
				if err != nil || renderErr != nil || !strings.Contains(string(content.HTML), `href="/local"`) {
					t.Fatal(content, err, renderErr)
				}
			default:
				if err != nil || !slices.Equal(doc.References(), []string{"valid"}) {
					t.Fatal(n, err, doc.References())
				}
			}
			n++
		}
		if n != 4 {
			t.Fatal(n)
		}
	}
	if calls != 2 {
		t.Fatalf("verified %d times, want once per iteration", calls)
	}
	first := false
	for doc, err := range (LinkPolicy{}).ScanEach([]string{"plain", slot}, func(string) (string, error) {
		t.Fatal("verified beyond break")
		return "", nil
	}) {
		if err != nil || len(doc.References()) != 0 {
			t.Fatalf("unexpected first item: %v, %v", doc.References(), err)
		}
		first = true
		break
	}
	if !first {
		t.Fatal("missing first item")
	}
}
