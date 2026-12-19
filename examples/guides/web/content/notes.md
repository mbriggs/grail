# Mention a teammate in a note

A packer writes “Ask Sam” on a shipment. A teammate can read Sam's name today and lose access tomorrow. Keep the note useful without copying the name into the search index.

## Start with ordinary formatting {#format}

Use [richtext.Parse](https://pkg.go.dev/github.com/mbriggs/grail/richtext#Parse) for formatted text with no references. Limit request bytes before parsing, reject parse errors and pass the result's HTML into the body of a page. Use its text for search. If you only want plain text, leave it as a string and let the view escape it.

A mention needs one more step. The editor sends a reference to a person. The shop decides whose name belongs there and who can read it.

## Save the reference {#store}

Save this in `domain/note_test.go` in either shop. The test uses a temporary signing key and a map in place of a staff directory. The editor supplies a caption that disagrees with the directory.

```go
package domain

import (
	"crypto/rand"
	"strings"
	"testing"
	"time"

	"github.com/mbriggs/grail/richtext"
	"github.com/mbriggs/grail/signed"
)

func TestPackingNote(t *testing.T) {
	key := make([]byte, 32)
	rand.Read(key)
	mentions, err := signed.New[string]("packing.mention", key)
	if err != nil {
		t.Fatal(err)
	}
	const person = "staff/42"
	token, err := mentions.Sign(person, time.Time{})
	if err != nil {
		t.Fatal(err)
	}
	source := "Ask <action-text-attachment sgid=\"" + token +
		"\" caption=\"Boss\">Boss</action-text-attachment>"
	note, err := richtext.Scan(source, mentions.Verify)
	if err != nil {
		t.Fatal(err)
	}
	if ids := note.References(); len(ids) != 1 || ids[0] != person {
		t.Fatalf("unexpected mentions %v", ids)
	}
	allowed := map[string]string{person: "Sam"}
	markup, index, err := note.Stored(allowed, "someone", "teammate")
	if err != nil {
		t.Fatal(err)
	}
	if index != "Ask teammate" || strings.Contains(markup, "Sam") || strings.Contains(markup, "Boss") {
		t.Fatal("the stored note retained a display name")
	}

	saved, err := richtext.Scan(markup, mentions.Verify)
	if err != nil {
		t.Fatal(err)
	}
	display, err := saved.Display(allowed, "someone")
	if err != nil || display.Text != "Ask Sam" {
		t.Fatalf("visible mention %q, %v", display.Text, err)
	}
	hidden, err := saved.Display(nil, "someone")
	if err != nil || hidden.Text != "Ask someone" || strings.Contains(string(hidden.HTML), token) {
		t.Fatalf("hidden mention %q, %v", hidden.Text, err)
	}
}
```

```bash
go test -count=1 -v ./domain -run '^TestPackingNote$'
```

Read the three strings side by side. Search sees **Ask teammate**. An authorized reader sees **Ask Sam**. Another reader sees **Ask someone**. The submitted caption never decides what appears.

## Resolve names for each reader {#visibility}

When saving, look up `note.References()` among the people the **writer** may mention. Store the two values returned by `Stored` with the shipment. Keep the markup private. When reading, scan that markup again and look up the references among the people the **reader** can see now. Render `Display`'s HTML. A verified ID alone grants no access.

For a list of shipments, use [ScanMany](https://pkg.go.dev/github.com/mbriggs/grail/richtext#ScanMany) and collect IDs across the page before querying the directory. Fetch visible names in one batch. If you cache the rendered page, include changes to visibility in the cache policy or keep the names outside the cached fragment.

## Keep old notes readable {#keys}

The test creates a new key every run. In an application, supply the same dedicated key to every process and keep it across restarts. The zero expiry here supports long-lived notes. When rotating, pass the old key first and the new key last to `signed.New`. Reissue stored references before retiring the old key. A signed ID can be read by anyone who holds the token, so keep private names and contact details out of it.
