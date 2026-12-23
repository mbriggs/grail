package webtest

import (
	"net/http/httptest"
	"strings"
	"testing"

	"golang.org/x/net/html"
)

func TestAssertText(t *testing.T) {
	for _, body := range []string{"<dd>A &amp; B</dd>", "<article><h2> A &amp; B\n</h2></article>"} {
		w := httptest.NewRecorder()
		w.Body.WriteString(body)
		AssertText(t, w, "A & B")
		if w.Body.String() != body {
			t.Fatal("consumed response")
		}
	}
	for _, body := range []string{
		"<title>42</title>", "<p>142</p>", "<p>Signed in as 42</p>", "<input value=42>", "<!--42-->",
		"<body><script>42</script>", "<body><style>42</style>", "<template>42</template>",
	} {
		doc, err := html.Parse(strings.NewReader(body))
		if err != nil {
			t.Fatal(err)
		}
		if found, _ := findText(doc, "42"); found {
			t.Errorf("matched 42 in %q", body)
		}
	}
}
