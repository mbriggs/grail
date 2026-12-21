package web_test

import (
	"bytes"
	"encoding/json"
	"net/url"
	"strings"
	"testing"

	"github.com/mbriggs/grail/internal/testcases"
	"github.com/mbriggs/grail/model"
	"github.com/mbriggs/grail/web"
	"golang.org/x/net/html"
	"golang.org/x/net/html/atom"
)

type note struct {
	Body string `db:"body" form:"body" control:"textarea" label:"Body"`
}

const noteBody = model.Field[note, string]("body")

var noteFields = web.RecordForm[note, note]("note")
var noteCases = []string{"", "line", "\n", "\n\nfirst\nsecond", "\r\n茶\r\n", "\rfirst", "</textarea><script>bad()</script>&amp;"}

func noteForm(initial string, values url.Values) (web.Form[note], string) {
	f, in := noteFields(web.Paths("/notes").Form(7), note{Body: initial}, formRequest(values))
	return f, in.Body
}

func textareaValue(t *testing.T, source string) string {
	t.Helper()
	doc, err := html.Parse(strings.NewReader(source))
	if err != nil {
		t.Fatal(err)
	}
	var field *html.Node
	for n := range doc.Descendants() {
		if n.DataAtom == atom.Textarea {
			if field != nil {
				t.Fatal("extra textarea")
			}
			field = n
		}
		if n.DataAtom == atom.Script {
			t.Fatal("unescaped body")
		}
	}
	if field == nil {
		t.Fatal("missing textarea", source)
	}
	if field.FirstChild == nil {
		return ""
	}
	return field.FirstChild.Data
}

func TestTextArea(t *testing.T) {
	for _, text := range noteCases {
		for _, values := range []url.Values{nil, {"note[body]": {text}}} {
			initial := text
			if values != nil {
				initial = "old"
			}
			f, body := noteForm(initial, values)
			if body != text || !f.Valid(model.Errors[note]{}) {
				t.Fatal(f, body)
			}
			var out bytes.Buffer
			if err := renderFields(&out, f, true); err != nil {
				t.Fatal(err)
			}
			want := strings.NewReplacer("\r\n", "\n", "\r", "\n").Replace(text)
			if got := textareaValue(t, out.String()); got != want {
				t.Errorf("%q rendered %q, want %q", text, got, want)
			}
		}
	}
}

func TestRailsTextArea(t *testing.T) {
	const ruby = `
require "action_view"
require "json"
view=ActionView::Base.empty
puts JSON.generate(JSON.parse(STDIN.read).map { |v| view.text_area(:note, :body, value: v) })
`
	raw, err := json.Marshal(noteCases)
	if err != nil {
		t.Fatal(err)
	}
	out := testcases.RailsFixture(t, []string{"actionview", "activesupport", "actionpack"}, bytes.NewReader(raw), "-e", ruby)
	var controls []string
	if err := json.Unmarshal(out, &controls); err != nil || len(controls) != len(noteCases) {
		t.Fatal(err, string(out))
	}
	for i, text := range noteCases {
		f, _ := noteForm(text, nil)
		var b bytes.Buffer
		if err := renderFields(&b, f, true); err != nil {
			t.Fatal(err)
		}
		if got, want := textareaValue(t, b.String()), textareaValue(t, controls[i]); got != want {
			t.Errorf("%q: got %q, Rails %q", text, got, want)
		}
	}
}
