package webtest

import (
	"bytes"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"

	"golang.org/x/net/html"
	"golang.org/x/net/html/atom"
)

// ExampleValues fills the visible scalar controls of a scaffolded form.
// Use a unique scope on the page. Set application-specific values such
// as foreign keys on the returned map before posting it. Supply the
// authenticity token, lock version and method override separately.
func ExampleValues(t testing.TB, w *httptest.ResponseRecorder, scope string) url.Values {
	t.Helper()
	doc, err := html.Parse(bytes.NewReader(w.Body.Bytes()))
	if err != nil {
		t.Fatal(err)
	}
	values := url.Values{}
	for n := range doc.Descendants() {
		if n.Type != html.ElementNode || (n.DataAtom != atom.Input && n.DataAtom != atom.Textarea) || !formInput(n) {
			continue
		}
		name, kind, mode := controlAttributes(n)
		if !strings.HasPrefix(name, scope+"[") || kind == "hidden" {
			continue
		}
		if values.Has(name) {
			t.Fatalf("webtest: duplicate example field %q", name)
		}
		setExampleValue(t, values, name, kind, mode)
	}
	if len(values) == 0 {
		t.Fatalf("webtest: no example fields for %q", scope)
	}
	return values
}

func controlAttributes(n *html.Node) (name, kind, mode string) {
	for _, a := range n.Attr {
		switch a.Key {
		case "name":
			name = a.Val
		case "type":
			kind = strings.ToLower(a.Val)
		case "inputmode":
			mode = a.Val
		}
	}
	return name, kind, mode
}
func setExampleValue(t testing.TB, values url.Values, name, kind, mode string) {
	t.Helper()
	switch kind {
	case "checkbox":
		values[name] = []string{"0", "1"}
	case "date":
		values.Set(name, "2024-02-29")
	case "datetime-local":
		values.Set(name, "2024-02-29T12:34:56.123")
	case "email":
		values.Set(name, "shop@example.org")
	case "number":
		values.Set(name, "7")
	case "", "text":
		switch mode {
		case "numeric":
			values.Set(name, "7")
		case "decimal":
			values.Set(name, "7.5")
		default:
			values.Set(name, "Example")
		}
	default:
		t.Fatalf("webtest: supply your own values for %q (%s)", name, kind)
	}
}
