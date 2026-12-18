package richtext

import (
	"encoding/json"
	"os"
	"os/exec"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/mbriggs/grail/internal/testcases"
	"github.com/mbriggs/grail/internal/testdb"
	"github.com/mbriggs/grail/signed"
)

// Exchange IDs in both directions. Rails resolves the records while
// the caller chooses which verified IDs can appear in each rendering.
func TestRailsAttachments(t *testing.T) {
	root := testcases.Reference(t, "GRAIL_RAILS_ROOT")
	db := testdb.Postgres(t)
	v, err := signed.New[string]("attachable", []byte("0123456789abcdef0123456789abcdef"))
	if err != nil {
		t.Fatal(err)
	}
	const ada, wave = "gid://notes/Person/1", "gid://notes/Emoji/1"
	token, err := v.SignURL(ada, time.Time{})
	if err != nil {
		t.Fatal(err)
	}
	cmd := exec.CommandContext(t.Context(), "ruby", "-I"+root+"/activesupport/lib", "-I"+root+"/activemodel/lib",
		"-I"+root+"/activerecord/lib", "-I"+root+"/actiontext/lib", "testdata/attachments.rb")
	cmd.Stdin = strings.NewReader(token)
	cmd.Env = append(os.Environ(), "GRAIL_TEST_URL="+db.Config().ConnString())
	out, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatal(err, string(out))
	}
	var rails struct{ Trix, Canonical, Text, Missing, Other string }
	if err := json.Unmarshal(out, &rails); err != nil || !strings.Contains(rails.Trix, "data-trix-attachment") {
		t.Fatal(err, string(out))
	}
	labels := map[string]string{ada: "@Ada <&>", wave: ":wave:"}
	for format, source := range map[string]string{"Trix": rails.Trix, "Action Text": rails.Canonical} {
		doc, err := Scan(source, v.Verify)
		if err != nil || !slices.Equal(doc.References(), []string{ada, wave, ada}) {
			t.Fatalf("%s references: got %q, want person, emoji, person: %v", format, doc.References(), err)
		}
		stored, _, err := doc.Stored(labels, "?", "#")
		if err != nil || stored != rails.Canonical {
			t.Fatalf("%s did not reproduce canonical Action Text markup: %v", format, err)
		}
		editor, err := doc.Editor(labels, "?")
		if err != nil || editor.Text != rails.Text {
			t.Fatalf("%s plain text: got %q, want %q: %v", format, editor.Text, rails.Text, err)
		}
	}
	slot := func(token string) string {
		return `<action-text-attachment sgid="` + token + `"></action-text-attachment>`
	}
	doc, err := Scan(slot(rails.Missing)+slot(rails.Other)+slot(token), v.Verify)
	if err != nil || !slices.Equal(doc.References(), []string{"gid://notes/Person/99", "", ada}) {
		t.Fatal(err, doc.References())
	}
	shown, err := doc.Display(labels, "?")
	if err != nil || shown.Text != "??@Ada <&>" {
		t.Fatal(err, shown)
	}
}
