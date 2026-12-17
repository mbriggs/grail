package web_test

import (
	"encoding/json"
	"html"
	"testing"
	"time"

	"github.com/mbriggs/grail/examples/once/domain"
	"github.com/mbriggs/grail/examples/once/opengraph"
	"github.com/mbriggs/grail/internal/testcases"
)

func TestBrowserLinkPreview(t *testing.T) {
	testcases.Reference(t, "GRAIL_PLAYWRIGHT")
	db, token, _ := twoReaders(t)
	const link = "https://archive.example/post"
	const lexxy = `<div class="og-embed__title"><a href="https://archive.example/post">Lexxy archive</a></div>`
	for editor, attrs := range map[string]string{
		"trix":  `filename="Trix archive" href="` + link + `"`,
		"lexxy": `content="` + html.EscapeString(lexxy) + `"`,
	} {
		body := `<p><a href="` + link + `">` + link + `</a></p><action-text-attachment content-type="` + opengraph.ContentType + `" ` + attrs + `></action-text-attachment>`
		if _, err := db.ExecContext(t.Context(), "INSERT INTO messages(room_id,creator_id,body,client_message_id,created_at) VALUES(2,1,?,?,?)", body, editor, time.Now().UnixMicro()); err != nil {
			t.Fatal(err)
		}
	}
	card, err := domain.PreviewLink(t.Context(), db, "chat.example", opengraph.Preview{
		Title: "A normal looking link", Description: "No <b>markup</b>", URL: "https://news.example/article",
		Image: `https://img.example/photo.png?from=" style="outline:9px solid red`,
	})
	if err != nil {
		t.Fatal(err)
	}
	payload, err := json.Marshal(card)
	if err != nil {
		t.Fatal(err)
	}
	runRoomBrowser(t, db, "preview", token, string(payload))
}
