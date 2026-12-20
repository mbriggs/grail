package web_test

import (
	"encoding/json"
	"html"
	"testing"
	"time"

	"github.com/mbriggs/grail/examples/campfire/chat"
	"github.com/mbriggs/grail/examples/campfire/opengraph"
	"github.com/mbriggs/grail/internal/testcases"
)

func TestBrowserLinkPreview(t *testing.T) {
	testcases.Reference(t, "GRAIL_PLAYWRIGHT")
	db, token, _ := twoReaders(t)
	matches, err := (chat.UserSearch{RoomID: 2, Query: "Kevin"}).Suggestions(t.Context(), db, 1)
	if err != nil || len(matches.Users) != 1 {
		t.Fatal("archive mention", err)
	}
	const link = "https://archive.example/post"
	const lexxy = `<div class="og-embed__title"><a href="https://archive.example/post">Lexxy archive</a></div>`
	const standalone = `<p><a href="` + link + `">` + link + `</a></p>`
	for editor, attrs := range map[string]string{
		"mixed": `filename="Mixed archive" href="` + link + `" caption="Example description"`,
		"trix":  `filename="Trix archive" href="` + link + `"`,
		"lexxy": `content="` + html.EscapeString(lexxy) + `"`,
	} {
		body := `<action-text-attachment content-type="` + opengraph.ContentType + `" ` + attrs + `></action-text-attachment>`
		if editor == "mixed" {
			body = `<div>Hey <action-text-attachment sgid="` + matches.Users[0].Token + `" content-type="application/vnd.campfire.mention"></action-text-attachment> check ` + body + `</div>`
		} else {
			body = standalone + body
		}
		if _, execErr := db.ExecContext(t.Context(), "INSERT INTO messages(room_id,creator_id,body,client_message_id,created_at) VALUES(2,1,?,?,?)", body, editor, time.Now().UnixMicro()); execErr != nil {
			t.Fatal(execErr)
		}
	}
	card, err := chat.PreviewLink(t.Context(), db, "chat.example", opengraph.Preview{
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
