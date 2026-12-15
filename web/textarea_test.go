package web_test

import (
	"bytes"
	"encoding/json"
	"net/url"
	"os/exec"
	"strings"
	"testing"

	"golang.org/x/net/html"
	"golang.org/x/net/html/atom"

	"github.com/mbriggs/grail/internal/testcases"
	"github.com/mbriggs/grail/model"
	"github.com/mbriggs/grail/params"
	"github.com/mbriggs/grail/web"
)

type note struct {
	Body string `db:"body"`
}

const noteBody = model.Field[note, string]("body")

var noteFields = params.Permit(noteBody)
var noteCases = []string{"", "line", "\n", "\n\nfirst\nsecond", "\r\n茶\r\n", "\rfirst", "</textarea><script>bad()</script>&amp;"}

func noteForm(initial string, values url.Values) (web.Form[note], string) {
	f := web.Bind(noteFields, "/notes", 7, values)
	body := web.TextArea(&f, noteBody, "Body", initial)
	return f, body
}

func textareaValue(t *testing.T, source string) string {
	t.Helper()
	doc, err := html.Parse(strings.NewReader(source))
	if err != nil {
		t.Fatal(err)
	}
	var field *html.Node
	for n := range doc.Descendants() {
		switch n.DataAtom {
		case atom.Textarea:
			if field != nil {
				t.Fatal("extra textarea")
			}
			field = n
		case atom.Script:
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
			if err := web.Templates().ExecuteTemplate(&out, "fields", f); err != nil {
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
	root := testcases.Reference(t, "GRAIL_RAILS_ROOT")
	const ruby = `
require "action_view"
require "json"
view=ActionView::Base.empty
puts JSON.generate(JSON.parse(STDIN.read).map { |v| view.text_area(:note, :body, value: v) })
`
	cmd := exec.CommandContext(t.Context(), "ruby", "-I"+root+"/actionview/lib", "-I"+root+"/activesupport/lib", "-I"+root+"/actionpack/lib", "-e", ruby)
	raw, err := json.Marshal(noteCases)
	if err != nil {
		t.Fatal(err)
	}
	cmd.Stdin = bytes.NewReader(raw)
	out, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatal(err, string(out))
	}
	var controls []string
	if err := json.Unmarshal(out, &controls); err != nil || len(controls) != len(noteCases) {
		t.Fatal(err, string(out))
	}
	for i, text := range noteCases {
		f, _ := noteForm(text, nil)
		var b bytes.Buffer
		if err := web.Templates().ExecuteTemplate(&b, "fields", f); err != nil {
			t.Fatal(err)
		}
		if got, want := textareaValue(t, b.String()), textareaValue(t, controls[i]); got != want {
			t.Errorf("%q: got %q, Rails %q", text, got, want)
		}
	}
}
