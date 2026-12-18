package opengraph

import (
	"net/http"
	"strings"
	"testing"
)

func TestPreviewDocument(t *testing.T) {
	const source = `<meta property="og:url" content="https://news.example/">
<meta property="og:title" content="café 茶 🐦">
<meta property="og:description" content="Hello World">
<meta property="og:image" content="https://img.example/photo.png">`
	want := Preview{"café 茶 🐦", "Hello World", "https://news.example/", "https://img.example/photo.png"}
	for _, attribute := range []string{"property", "name"} {
		for _, desc := range []string{"Hello World", "Hello â\u0080\u0099World", "Hello \xffWorld", "Hello <script>World</script>", "Hello &#x3c;img src=x&#x3e;World"} {
			input := strings.ReplaceAll(source, "property", attribute)
			input = strings.Replace(input, "Hello World", desc, 1)
			if got := document([]byte(input)); got != want {
				t.Errorf("%s %q: %+v", attribute, desc, got)
			}
		}
	}
}

func TestOptionalPreviewFields(t *testing.T) {
	const raw = "https://news.example/original"
	const required = `<meta property="og:title" content="Title"><meta property="og:description" content="Description">`
	for _, value := range []string{"", "/relative", "foo", "https/incorrect", "~/etc/password", "file:///local"} {
		input := required
		if value != "" {
			input += `<meta name="og:url" content="` + value + `"><meta name="og:image" content="` + value + `">`
		}
		p := fetch(t.Context(), raw, fixture(func(r *http.Request) *http.Response {
			if r.Method != "GET" || r.URL.String() != raw {
				t.Fatalf("unexpected image request for %q", value)
			}
			return response("text/html", input)
		}))
		if p == nil || p.URL != raw || p.Image != "" {
			t.Errorf("%q: %+v", value, p)
		}
	}
}
