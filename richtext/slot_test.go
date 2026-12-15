package richtext

import (
	"strings"
	"testing"
)

// Treat both the identifier and the database label as untrusted data.
// A retained label is presentation only, even on the next parse.
func TestSlotRoundTrip(t *testing.T) {
	const input = `<action-text-attachment sgid="x&quot; onclick=&quot;y" contenteditable="true" content="fake"><action-text-attachment sgid="nested"></action-text-attachment></action-text-attachment>`
	var tokens []string
	editor, err := parse(input, func(token string) (slot, error) {
		tokens = append(tokens, token)
		return slot{label: "<b>&", retain: true}, nil
	})
	if err != nil || len(tokens) != 1 || tokens[0] != `x" onclick="y` || editor.Text != "<b>&" {
		t.Fatal(tokens, editor, err)
	}
	if editor.HTML != `<action-text-attachment sgid="x&#34; onclick=&#34;y">&lt;b&gt;&amp;</action-text-attachment>` {
		t.Fatal(editor.HTML)
	}
	display, err := parse(string(editor.HTML), func(token string) (slot, error) {
		if token != tokens[0] {
			t.Fatal(token)
		}
		return slot{label: "new <name>"}, nil
	})
	if err != nil || display.Text != "new <name>" || display.HTML != "new &lt;name&gt;" {
		t.Fatal(display, err)
	}
	if _, err := parse(strings.Repeat("<b>", 101)+input, func(string) (slot, error) {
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
