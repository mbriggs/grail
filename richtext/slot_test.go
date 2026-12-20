package richtext

import (
	"errors"
	"strings"
	"testing"
)

// Treat both the identifier and the database label as untrusted data.
// A retained label is presentation only, even on the next parse.
func TestSlotRoundTrip(t *testing.T) {
	const input = `<action-text-attachment sgid="x&quot; onclick=&quot;y" contenteditable="true" content="fake"><action-text-attachment sgid="nested"></action-text-attachment></action-text-attachment>`
	parse := LinkPolicy{}.parse
	var tokens []string
	editor, err := parse(input, func(token string, _ Inline) (slot, error) {
		tokens = append(tokens, token)
		return slot{label: "<b>&", retain: true}, nil
	})
	if err != nil || len(tokens) != 1 || tokens[0] != `x" onclick="y` || editor.Text != "<b>&" {
		t.Fatal(tokens, editor, err)
	}
	if editor.HTML != `<action-text-attachment sgid="x&#34; onclick=&#34;y">&lt;b&gt;&amp;</action-text-attachment>` {
		t.Fatal(editor.HTML)
	}
	display, err := parse(string(editor.HTML), func(token string, _ Inline) (slot, error) {
		if token != tokens[0] {
			t.Fatal(token)
		}
		return slot{label: "new <name>"}, nil
	})
	if err != nil || display.Text != "new <name>" || display.HTML != "new &lt;name&gt;" {
		t.Fatal(display, err)
	}
	if _, err := parse(strings.Repeat("<b>", 101)+input, func(string, Inline) (slot, error) {
		t.Fatal("resolved a slot beyond the depth bound")
		return slot{}, nil
	}); err == nil {
		t.Fatal("missing nesting error")
	}
}

func TestSlotText(t *testing.T) {
	const ref = `<action-text-attachment sgid="v"></action-text-attachment>`
	doc, err := Scan("a"+ref+"<b>!</b>", func(string) (string, error) { return "v", nil })
	if err != nil {
		t.Fatal(err)
	}
	for _, labels := range []map[string]string{nil, {"v": "Name\n"}} {
		shown, err := doc.Display(labels, "Name\n")
		if err != nil {
			t.Fatal(err)
		}
		plain, err := Parse(string(shown.HTML))
		if err != nil || shown != plain || shown.Text != "aName!" {
			t.Errorf("display %q, parsed %q: %v", shown, plain, err)
		}
	}
}

func TestTrixFigure(t *testing.T) {
	const canonical = `<action-text-attachment sgid="ok"></action-text-attachment>`
	for _, tc := range []struct{ payload, id string }{
		{`{"sgid":"ok","filename":"spoof","url":"spoof","content":"spoof"}`, "visible"},
		{`{"sgid":"wrong"}`, ""},
		{`{"sgid":"wrong","sgid":"ok"}`, ""},
		{`{"SGID":"ok"}`, ""},
		{`{"sgid":"ok"}!`, ""},
		{`{"sgid":123}`, ""},
		{`{}`, ""},
	} {
		input := `<figure data-trix-attachment='` + tc.payload + `' data-trix-attributes='{"sgid":"ok","caption":"spoof"}'><figcaption>spoof</figcaption>` + canonical + `</figure>`
		doc, err := Scan(input, func(token string) (string, error) {
			if token == "ok" {
				return "visible", nil
			}
			return "", errors.New("invalid")
		})
		if ids := doc.References(); err != nil || len(ids) != 1 || ids[0] != tc.id {
			t.Fatalf("%s: %q %v", tc.payload, ids, err)
		}
		if plain, parseErr := Parse(input); parseErr != nil || plain != (Content{}) {
			t.Fatal(plain, parseErr)
		}
		want := "missing"
		if tc.id != "" {
			want = canonical
		}
		stored, _, err := doc.Stored(map[string]string{"visible": "photo.jpg"}, "missing", "#")
		if err != nil || stored != want {
			t.Fatal(stored, err)
		}
	}
}

func TestAttachmentText(t *testing.T) {
	const source = `read <action-text-attachment sgid="ok"></action-text-attachment>!`
	original, err := Scan(source, func(string) (string, error) { return "card", nil })
	if err != nil {
		t.Fatal(err)
	}
	labels := map[string]string{"card": "summary"}
	doc := original.WithPlainText(func(id, label string) string {
		if id != "card" || label != "summary" {
			t.Fatal(id, label)
		}
		return ""
	})
	shown, err := doc.Display(labels, "missing")
	if err != nil || shown.HTML != "read summary!" || shown.Text != "read !" {
		t.Fatal(shown, err)
	}
	edit, err := doc.Editor(labels, "missing")
	if err != nil || edit.Text != shown.Text {
		t.Fatal(edit, err)
	}
	missing, err := doc.Display(nil, "missing")
	if err != nil || missing.Text != "read missing!" {
		t.Fatal(missing, err)
	}
	markup, text, err := doc.Stored(labels, "missing", "@")
	if err != nil || markup != source || text != "read @!" {
		t.Fatal(markup, text, err)
	}
	before, err := original.Display(labels, "missing")
	if err != nil || before.Text != "read summary!" {
		t.Fatal(before, err)
	}
}
