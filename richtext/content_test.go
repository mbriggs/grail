package richtext

import (
	"html/template"
	"io"
	"net/url"
	"regexp"
	"slices"
	"strings"
	"testing"

	"github.com/mbriggs/grail/internal/errtree"
	"golang.org/x/net/html"
	"golang.org/x/net/html/atom"
)

func TestContent(t *testing.T) {
	doc, err := Parse(`<p>Hello <strong>Fish &amp; chips</strong></p><div><s>s</s><u>u</u><mark>m</mark></div><pre data-language="go">a<br>b</pre>`)
	if err != nil {
		t.Fatal(err)
	}
	if doc.Text != "Hello Fish & chips\n\nsum\na\nb" {
		t.Fatalf("%q", doc.Text)
	}
	if !strings.Contains(string(doc.HTML), `<pre data-language="go">a<br>b</pre>`) {
		t.Fatal(doc.HTML)
	}
}

func TestPreformattedEdit(t *testing.T) {
	for _, prefix := range []string{"", "<!-- removed -->", "<img>"} {
		for n := 0; n <= 3; n++ {
			body := strings.Repeat("\n", n) + "  code"
			source := "<pre data-language=go>" + prefix + body + "</pre>"
			want := body
			if prefix == "" {
				want = strings.TrimPrefix(body, "\n")
			}
			doc, err := Parse(source)
			if err != nil || doc.Text != want {
				t.Fatalf("%q: got %q, %v", source, doc.Text, err)
			}
			if edited, err := Parse(string(doc.HTML)); err != nil || edited != doc {
				t.Errorf("%q: changed on edit from %q to %q, %v", source, doc, edited, err)
			}
		}
	}
}

func TestAttachmentsRequireResolution(t *testing.T) {
	doc, err := Parse(`before<action-text-attachment sgid="opaque" caption="fake"><b>fake</b></action-text-attachment>after`)
	if err != nil || doc.HTML != "beforeafter" || doc.Text != "beforeafter" {
		t.Fatal(doc, err)
	}
}

func TestLinksAndFormatting(t *testing.T) {
	input := `<p id=x style="display:none" onclick="oops()"><img src=x>Hi<script>hidden</script><a href="java&#x73;cript:alert(1)">click</a><a href="data:text/html,hello">data</a><a href="https://example.org/" onmouseover=x>ok</a></p><svg><a href="https://example.org">x</a></svg>`
	doc, err := Parse(input)
	if err != nil {
		t.Fatal(err)
	}
	if doc.HTML != `<p>Hi<a>click</a><a>data</a><a href="https://example.org/">ok</a></p>` {
		t.Fatal(doc.HTML)
	}
	if doc.Text != "Hiclickdataok" {
		t.Fatal(doc.Text)
	}
}

func TestStructuralWrappers(t *testing.T) {
	for _, tc := range []struct{ input, html, text string }{
		{`<article onclick="ignore()"><section><p>Fish &amp; <b>chips</b></p></section><script>ignore()</script></article>`, "<p>Fish &amp; <b>chips</b></p>", "Fish & chips"},
		{`<section><template>hidden</template><svg><title>hidden</title></svg><iframe>hidden</iframe>ok</section>`, "ok", "ok"},
		{`<ol><section><li>one</li><li>two</li></section><li>three</li></ol>`, "<ol><li>one</li><li>two</li><li>three</li></ol>", "1. one\n2. two\n3. three"},
	} {
		doc, err := Parse(tc.input)
		if err != nil || string(doc.HTML) != tc.html || doc.Text != tc.text {
			t.Errorf("%s: %+v, %v", tc.input, doc, err)
		}
		if edited, err := Parse(string(doc.HTML)); err != nil || edited != doc {
			t.Errorf("changed on edit: %+v, %v", edited, err)
		}
	}
	if _, err := Parse(strings.Repeat("<section>", 101) + "deep"); err == nil {
		t.Error("wrappers bypassed nesting limit")
	}
}

func TestListsAndTables(t *testing.T) {
	doc, err := Parse(`<ol><li>one</li><li>two</li></ol><table><tr><td>left</td><td>right</td></tr></table>`)
	if err != nil || !strings.Contains(doc.Text, "1. one\n2. two") || !strings.HasSuffix(doc.Text, "left\tright") || !strings.Contains(string(doc.HTML), "<table>") {
		t.Fatal(doc, err)
	}
	again, err := Parse(string(doc.HTML))
	if err != nil || again != doc {
		t.Fatal("format changed on edit", again, err)
	}
}

func FuzzDisplayMarkup(f *testing.F) {
	wholeRun := regexp.MustCompile(`(?s).+`)
	f.Add("plain 茶 > 'quote'\n\n")
	f.Add("mixed\rreturn\x00\n")
	f.Add("plain &amp; simple")
	f.Add(`<p>&lt;script&gt; &#58;wave: &amp; &#39;</p><pre><code>:icon:</code></pre>`)
	f.Add("<li><section><li>x</li>y")
	f.Add("<a><table><a>x</a>y")
	f.Add("Hel\n<script>ignored</script>lo")
	f.Add(`<p>hello <b>world</b><br></p>`)
	f.Add(`<a href="https://example.org" onclick="bad">x</a>`)
	f.Add(`<table><svg><a>x</a></svg></table>`)
	f.Add(`<pre data-language="&quot; onfocus=bad"><code>&lt;b&gt;</code></pre>`)
	f.Add(`<math><annotation-xml encoding="text/html"><a href="javascript:bad">x</a></annotation-xml></math>`)
	f.Add(`<cite class="mention" title="author">A &amp; B <a href="https://example.org/">#</a></cite>`)
	f.Add(`<blockquote><ul><li><p>one</p><li>two</ul></blockquote>`)
	allowed := strings.Fields("a b strong i em s strike del u mark span code kbd sub sup div pre cite blockquote tr figcaption td th table tbody thead tfoot figure ul ol p h1 h2 h3 h4 h5 h6 li br hr")
	f.Fuzz(func(t *testing.T, source string) {
		if len(source) > 8192 {
			return
		}
		// Compare one pass, before canonicalization can hide a difference.
		if !strings.Contains(source, "<") {
			got, err := new(writer).parse(source)
			want, refErr := new(writer).parseFragment(source, 0)
			if err != nil || refErr != nil || got != want {
				t.Fatalf("text %q: got %#v (%v), HTML5 %#v (%v)", source, got, err, want, refErr)
			}
		}
		doc, err := Parse(source)
		if err != nil {
			return
		}
		// Decoding and escaping each replaceable text run must be lossless.
		// #nosec G203 -- The round-trip oracle explicitly escapes every decoded text run.
		if got := ReplaceText(doc.HTML, wholeRun, func(text string) template.HTML { return template.HTML(html.EscapeString(text)) }); got != doc.HTML {
			t.Fatalf("text round trip: %q became %q", doc.HTML, got)
		}
		again, err := Parse(string(doc.HTML))
		if err != nil || again != doc {
			t.Fatalf("changed on edit: %q then %q: %v", doc, again, err)
		}
		check := func(tag string, attrs []html.Attribute) {
			if !slices.Contains(allowed, tag) || len(attrs) > 1 {
				t.Fatal(tag, attrs)
			}
			for _, a := range attrs {
				if a.Namespace != "" {
					t.Fatal(tag, a)
				}
				if tag == "pre" && a.Key == "data-language" {
					continue
				}
				u, parseErr := url.Parse(a.Val)
				if tag != "a" || a.Key != "href" || parseErr != nil || u.Hostname() == "" || u.User != nil || (u.Scheme != "https" && u.Scheme != "http") {
					t.Fatal(tag, a)
				}
			}
		}
		// Check the serialized tags and the DOM after HTML5 tree repair.
		z := html.NewTokenizer(strings.NewReader(string(doc.HTML)))
	tokens:
		for {
			switch z.Next() {
			case html.ErrorToken:
				break tokens
			case html.TextToken:
			case html.StartTagToken, html.EndTagToken:
				token := z.Token()
				check(token.Data, token.Attr)
			case html.SelfClosingTagToken, html.CommentToken, html.DoctypeToken:
				t.Fatal("unexpected markup")
			}
		}
		if !errtree.Exact(z.Err(), io.EOF) {
			t.Fatal(z.Err())
		}
		parent := &html.Node{Type: html.ElementNode, Data: "div", DataAtom: atom.Div}
		nodes, err := html.ParseFragment(strings.NewReader(string(doc.HTML)), parent)
		if err != nil {
			t.Fatal(err)
		}
		for _, n := range nodes {
			parent.AppendChild(n)
		}
		for n := range parent.Descendants() {
			if n.Type == html.TextNode {
				continue
			}
			if n.Type != html.ElementNode || n.Namespace != "" {
				t.Fatal(n.Type, n.Namespace, n.Data)
			}
			check(n.Data, n.Attr)
		}
	})
}

func TestFilteredText(t *testing.T) {
	for _, gap := range []string{"<script>removed</script>", "<!-- split -->", "<img>", "<aside></aside>", "<action-text-attachment></action-text-attachment>"} {
		source := "<div>Hel\n" + gap + "lo\n<b>!</b></div>"
		doc, err := Parse(source)
		if err != nil {
			t.Fatal(err)
		}
		again, err := Parse(string(doc.HTML))
		if err != nil || again != doc || doc.Text != "Hel\nlo!" {
			t.Errorf("%s: %q then %q, %v", gap, doc, again, err)
		}
	}
}
