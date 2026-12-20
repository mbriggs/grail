# Use a photo twice in a packing note

A packer needs to check the seal on a tin of tea, then leave it visible
when wrapping the tin. The instructions show the same photo twice with
different captions. What happens to those captions when the photo goes
private?

## Look up the photo once {#lookup}

A Trix editor sends a figure for each placement. The photo has one ID,
so the shop can fetch it once. Grail remembers where each figure goes.

Create `domain/gallery_test.go` in the [shop](/guides/shop). This test builds
the figures a Trix editor would submit. A map stands in for the photos the
current reader can see.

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

func TestPackingPhotos(t *testing.T) {
	key := make([]byte, 32)
	rand.Read(key)
	photos, err := signed.New[string]("packing.photo", key)
	if err != nil {
		t.Fatal(err)
	}
	const id = "photo/42"
	token, err := photos.SignURL(id, time.Time{})
	if err != nil {
		t.Fatal(err)
	}
	figure := func(caption string) string {
		t.Helper()
		html, err := richtext.GalleryFigure(token, caption)
		if err != nil {
			t.Fatal(err)
		}
		return html
	}
	source := "<div>" + figure("Check the seal") +
		figure("Leave it visible") + "</div>"
	links := richtext.LinkPolicy{LocalPaths: true}
	draft, err := links.ParseGallery(source)
	if err != nil {
		t.Fatal(err)
	}
	note, err := draft.Verify(photos.Verify)
	if err != nil {
		t.Fatal(err)
	}
	if ids := note.References(); len(ids) != 1 || ids[0] != id {
		t.Fatalf("expected one photo, got %v", ids)
	}

	visible := map[string]richtext.Preview{
		id: {URL: "/photos/42", Filename: "seal.png", Media: "image/png"},
	}
	shown, err := note.Display(visible)
	if err != nil {
		t.Fatal(err)
	}
	if strings.Count(string(shown.HTML), "<img ") != 2 ||
		shown.Text != "[Check the seal][Leave it visible]" {
		t.Fatalf("unexpected instructions %q", shown.Text)
	}
	delete(visible, id)
	hidden, err := note.Display(visible)
	if err != nil || hidden.Text != "" || hidden.HTML != "" {
		t.Fatal("expected both photos and captions to disappear", err)
	}
}
```

```bash
go test -count=1 -v ./domain -run '^TestPackingPhotos$'
```

Try removing `delete(visible, id)`. The last assertion fails because the
reader can still see both captions. Restore the line and run the test again.

## Save a note {#save}

Limit the request body before reading it. Use
[`ParseGallery`](https://pkg.go.dev/github.com/mbriggs/grail/richtext#LinkPolicy.ParseGallery)
for the editor value. A gallery can contain up to 32 figures. The test
creates a temporary key. An application needs the
[same signing key](/guides/notes#keys) each time it reads a note.

Inside the save transaction, check the note’s revision. If the editor
uploaded new photos, claim them for this note and use `draft.ReplaceTokens`
to replace their temporary grants with permanent references. Keep the
returned draft. A repeated grant needs only one replacement.

Call `draft.Verify(photos.Verify)`. A rejected token fails the whole save.
Look up `note.References()` in one query scoped to the writer’s permissions.
If any photo is missing, roll back the save. Otherwise store the markup
from `note.Stored()` with the note. It keeps the signed references and
captions and drops the editor’s preview URLs.

## Show the note tomorrow {#read}

Parse and verify the stored markup again. Fetch the photos the reader can
see today. Key the preview map by **photo ID**. The database can return
the rows in any order. The shop supplies fresh URLs and checks access
again when serving each image.

Use `note.Display(visible)` for the reader. Use its text for a search result
that this reader can see. A shared index of captions could reveal a photo
that a reader has lost access to. For an editor, `note.Editor(visible)`
rebuilds Trix figures with current previews.
