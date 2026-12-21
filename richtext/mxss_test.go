package richtext

import (
	"bytes"
	"net/url"
	"slices"
	"strings"
	"testing"

	"github.com/mbriggs/grail/internal/testcases"
	"golang.org/x/net/html"
	"golang.org/x/net/html/atom"
)

var allowedMXSSTags = strings.Fields("a b strong i em s strike del u mark span code kbd sub sup div pre cite blockquote tr figcaption td th table tbody thead tfoot figure ul ol p h1 h2 h3 h4 h5 h6 li br hr")

func TestMXSSCorpus(t *testing.T) {
	testcases.Corpus(t, "testdata/mxss/*.html", 64<<10, func(t *testing.T, data []byte) {
		raw := string(data)
		parsed, err := Parse(raw)
		if err != nil {
			t.Fatal(err)
		}
		again, err := Parse(string(parsed.HTML))
		testcases.RoundTrip(t, parsed, again, err)
		assertSafeFragment(t, string(parsed.HTML))

		doc, err := Scan(raw, func(token string) (string, error) { return "ref:" + token, nil })
		if err != nil {
			t.Fatal(err)
		}
		shown, err := doc.Display(nil, "?")
		if err != nil {
			t.Fatal(err)
		}
		assertSafeFragment(t, string(shown.HTML))
	})
}

// Re-parse and re-serialize through HTML5 twice to catch mutation-XSS
// namespace or foster-parenting transitions before browser execution.
func assertSafeFragment(t *testing.T, markup string) {
	t.Helper()
	current := markup
	for pass := range 2 {
		parent := &html.Node{Type: html.ElementNode, Data: "div", DataAtom: atom.Div}
		nodes, err := html.ParseFragment(strings.NewReader(current), parent)
		if err != nil {
			t.Fatalf("pass %d parse: %v", pass, err)
		}
		for _, n := range nodes {
			parent.AppendChild(n)
		}
		var out bytes.Buffer
		for c := parent.FirstChild; c != nil; c = c.NextSibling {
			if err := html.Render(&out, c); err != nil {
				t.Fatalf("pass %d render: %v", pass, err)
			}
		}
		for n := range parent.Descendants() {
			if n.Type == html.TextNode {
				continue
			}
			if n.Type != html.ElementNode || n.Namespace != "" || !slices.Contains(allowedMXSSTags, n.Data) {
				t.Fatalf("pass %d disallowed node type=%v ns=%q tag=%q in %q", pass, n.Type, n.Namespace, n.Data, current)
			}
			for _, a := range n.Attr {
				if a.Namespace != "" || strings.HasPrefix(strings.ToLower(a.Key), "on") {
					t.Fatalf("pass %d disallowed attribute %+v on <%s> in %q", pass, a, n.Data, current)
				}
				if n.Data == "pre" && a.Key == "data-language" {
					continue
				}
				u, parseErr := url.Parse(a.Val)
				if n.Data != "a" || a.Key != "href" || parseErr != nil || u.Hostname() == "" || u.User != nil || (u.Scheme != "https" && u.Scheme != "http") {
					t.Fatalf("pass %d unsafe attribute %+v on <%s> in %q", pass, a, n.Data, current)
				}
			}
		}
		current = out.String()
	}
}
