package web_test

import (
	"encoding/json"
	"testing"

	"github.com/mbriggs/grail/examples/once/domain"
	"github.com/mbriggs/grail/examples/once/opengraph"
	"github.com/mbriggs/grail/internal/testcases"
)

func TestBrowserLinkPreview(t *testing.T) {
	testcases.Reference(t, "GRAIL_PLAYWRIGHT")
	db, token, _ := twoReaders(t)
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
