package richtext

import (
	"html"
	"strings"
	"testing"
	"time"
	"unicode/utf8"

	"github.com/mbriggs/grail/signed"
)

func FuzzReferenceVisibility(f *testing.F) {
	v, err := signed.New[string]("mention", make([]byte, 32))
	if err != nil {
		f.Fatal(err)
	}
	f.Add("Ada", "<Ada>", true)
	f.Add("Bob", "A & B", false)
	f.Add("", "forged", true)
	f.Fuzz(func(t *testing.T, id, label string, visible bool) {
		if len(id)+len(label) > 8192 || !utf8.ValidString(id) || !utf8.ValidString(label) {
			return
		}
		token, err := v.Sign(id, time.Time{})
		if err != nil {
			t.Fatal(err)
		}
		slot := func(s string) string {
			return `<action-text-attachment sgid="` + s + `" caption="spoof">fake</action-text-attachment>`
		}
		figure := `<figure data-trix-attachment='{"sgid":"` + token + `","filename":"spoof"}'>fake</figure>`
		doc, err := Scan(figure+slot(token+"x"), v.Verify)
		if err != nil {
			t.Fatal(err)
		}
		for _, allowed := range []bool{visible, !visible, visible} {
			labels := map[string]string{"": "forged"}
			if allowed {
				labels[id] = label
			}
			want := "?"
			keep := allowed && id != "" && label != ""
			if keep {
				want = strings.ReplaceAll(html.EscapeString(label), "\r", "&#13;")
			}
			shown, err := doc.Display(labels, "?")
			if err != nil || string(shown.HTML) != want+"?" {
				t.Fatalf("display %q, want %q: %v", shown.HTML, want+"?", err)
			}
			edit, err := doc.Editor(labels, "?")
			if err != nil {
				t.Fatal(err)
			}
			expected, markup, search := "??", "??", "??"
			if keep {
				start := `<action-text-attachment sgid="` + token + `">`
				const end = `</action-text-attachment>?`
				expected, markup, search = start+want+end, start+end, "#?"
			}
			if string(edit.HTML) != expected {
				t.Fatalf("editor %q, want %q", edit.HTML, expected)
			}
			stored, index, err := doc.Stored(labels, "?", "#")
			if err != nil || stored != markup || index != search {
				t.Fatalf("stored %q index %q: %v", stored, index, err)
			}
		}
	})
}
