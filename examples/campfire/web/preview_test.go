package web_test

import (
	"encoding/json"
	"testing"
	"time"

	"github.com/mbriggs/grail/examples/campfire/chat"
	"github.com/mbriggs/grail/examples/campfire/opengraph"
	"github.com/mbriggs/grail/internal/testcases"
	"github.com/mbriggs/grail/record/sqlite"
)

func TestBrowserLinkPreview(t *testing.T) {
	testcases.Reference(t, "GRAIL_PLAYWRIGHT")
	db, token, _ := twoReaders(t)
	records := sqlite.Wrap(db)
	matches, err := (chat.UserSearch{RoomID: 2, Query: "Kevin"}).Suggestions(t.Context(), records, 1)
	if err != nil || len(matches.Users) != 1 {
		t.Fatal("mention", err)
	}
	const link = "https://archive.example/post"
	const standalone = `<p><a href="` + link + `">` + link + `</a></p>`
	for _, title := range []string{"Standalone preview", "Mixed preview"} {
		preview, previewErr := chat.PreviewLink(t.Context(), records, "chat.example", opengraph.Preview{Title: title, URL: link, Description: "Example description"})
		if previewErr != nil {
			t.Fatal(previewErr)
		}
		body := `<action-text-attachment sgid="` + preview.SGID + `" content-type="` + opengraph.ContentType + `"></action-text-attachment>`
		if title == "Mixed preview" {
			body = `<div>Hey <action-text-attachment sgid="` + matches.Users[0].Token + `" content-type="application/vnd.campfire.mention"></action-text-attachment> check ` + body + `</div>`
		} else {
			body = standalone + body
		}
		if _, execErr := db.ExecContext(t.Context(), "INSERT INTO messages(room_id,creator_id,body,client_message_id,created_at) VALUES(2,1,?,?,?)", body, title, time.Now().UnixMicro()); execErr != nil {
			t.Fatal(execErr)
		}
	}
	card, err := chat.PreviewLink(t.Context(), records, "chat.example", opengraph.Preview{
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
