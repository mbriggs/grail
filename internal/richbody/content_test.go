package richbody

import (
	"strings"
	"testing"
)

// Treat both the identifier and the database label as untrusted data.
// A retained label is presentation only, even on the next parse.
func TestSlotRoundTrip(t *testing.T) {
	const input = `<action-text-attachment sgid="x&quot; onclick=&quot;y" sgid="ignored" contenteditable="true" content="fake"><action-text-attachment sgid="nested"></action-text-attachment></action-text-attachment>`
	var tokens []string
	editor, err := parse(input, func(token string) (string, bool) {
		tokens = append(tokens, token)
		return "<b>&", true
	})
	if err != nil || len(tokens) != 1 || tokens[0] != `x" onclick="y` || editor.Text != "<b>&" {
		t.Fatal(tokens, editor, err)
	}
	if editor.HTML != `<action-text-attachment sgid="x&#34; onclick=&#34;y">&lt;b&gt;&amp;</action-text-attachment>` {
		t.Fatal(editor.HTML)
	}
	display, err := parse(string(editor.HTML), func(token string) (string, bool) {
		if token != tokens[0] {
			t.Fatal(token)
		}
		return "new <name>", false
	})
	if err != nil || display.Text != "new <name>" || display.HTML != "new &lt;name&gt;" {
		t.Fatal(display, err)
	}
	if _, err := parse(strings.Repeat("<b>", 101)+input, func(string) (string, bool) {
		t.Fatal("resolved a slot beyond the depth bound")
		return "", false
	}); err == nil {
		t.Fatal("missing nesting error")
	}
}
