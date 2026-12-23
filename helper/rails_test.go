package helper_test

import (
	"encoding/json"
	"os"
	"reflect"
	"slices"
	"strings"
	"testing"

	"github.com/mbriggs/grail/internal/view"
	"golang.org/x/net/html"
)

// The expected output came from Rails. See testdata/rails.rb to refresh it.
func TestRailsOutput(t *testing.T) {
	t.Parallel()
	data, err := os.ReadFile("testdata/rails.json")
	if err != nil {
		t.Fatal(err)
	}
	var want struct {
		Rails string
		Cases []struct{ Call, HTML string }
	}
	if err = json.Unmarshal(data, &want); err != nil {
		t.Fatal(err)
	}
	source, err := os.ReadFile("testdata/cases.txt")
	if err != nil {
		t.Fatal(err)
	}
	var calls []string
	for line := range strings.Lines(string(source)) {
		if line = strings.TrimSuffix(line, "\n"); line != "" && line[0] != '#' {
			calls = append(calls, line)
		}
	}
	if len(calls) != len(want.Cases) {
		t.Fatalf("%d cases, %d Rails results: rerun testdata/rails.rb", len(calls), len(want.Cases))
	}
	for i, test := range want.Cases {
		if calls[i] != test.Call {
			t.Fatalf("case %d changed to %s: rerun testdata/rails.rb", i, calls[i])
		}
		tmpl, err := view.Compile("case.html.grail", "{{ "+test.Call+" }}", reflect.TypeFor[string](), reflect.TypeFor[struct{}]())
		if err != nil {
			t.Errorf("%s: %v", test.Call, err)
			continue
		}
		got, err := tmpl.Render("", struct{}{})
		if err != nil || normalize(string(got)) != normalize(test.HTML) {
			t.Errorf("%s\n grail %s %v\n rails %s", test.Call, got, err, test.HTML)
		}
	}
}

// html/template and Rails spell some entities differently, and attribute order
// has no meaning. Keep every other difference.
func normalize(src string) string {
	src = strings.NewReplacer("&#34;", "&quot;", "&#43;", "+").Replace(src)
	var out strings.Builder
	z := html.NewTokenizer(strings.NewReader(src))
	for z.Next() != html.ErrorToken {
		raw := string(z.Raw())
		token := z.Token()
		if token.Type == html.TextToken {
			out.WriteString(raw)
			continue
		}
		if token.Type == html.SelfClosingTagToken {
			token.Type = html.StartTagToken // Rails writes <br />.
		}
		slices.SortFunc(token.Attr, func(a, b html.Attribute) int { return strings.Compare(a.Key, b.Key) })
		out.WriteString(token.String())
	}
	return out.String()
}
