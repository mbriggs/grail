package richtext_test

import (
	"errors"
	"html/template"
	"strings"
	"testing"

	"github.com/mbriggs/grail/richtext"
)

func TestEditorAttachment(t *testing.T) {
	const slot = `<action-text-attachment sgid="ok" content-type="fake" content="forged">fake</action-text-attachment>`
	verify := func(token string) (string, error) { return token, nil }
	doc, err := richtext.Scan(slot+strings.Replace(slot, "ok", "hidden", 1), verify)
	if err != nil {
		t.Fatal(err)
	}
	labels := map[string]string{"ok": "<Ada>"}
	edit, err := doc.EditorWith(labels, "?", func(id, label string) (string, template.HTML, error) {
		if id != "ok" || label != "<Ada>" {
			t.Fatal(id, label)
		}
		return `type" unsafe="`, `<span class="person">&lt;Ada&gt;</span>`, nil
	})
	const want = `<action-text-attachment sgid="ok" content-type="type&#34; unsafe=&#34;" content="&lt;span class=&#34;person&#34;&gt;&amp;lt;Ada&amp;gt;&lt;/span&gt;">&lt;Ada&gt;</action-text-attachment>?`
	if err != nil || edit.HTML != want || edit.Text != "<Ada>?" {
		t.Fatal(edit, err)
	}
	again, err := richtext.Scan(string(edit.HTML), verify)
	if err != nil {
		t.Fatal(err)
	}
	markup, _, err := again.Stored(labels, "?", "#")
	if err != nil || markup != `<action-text-attachment sgid="ok"></action-text-attachment>?` {
		t.Fatal(markup, err)
	}
	denied := errors.New("denied")
	out, err := doc.EditorWith(labels, "?", func(string, string) (string, template.HTML, error) { return "", "", denied })
	if !errors.Is(err, denied) || out != (richtext.Content{}) {
		t.Fatal(out, err)
	}
}
