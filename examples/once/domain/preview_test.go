package domain

import (
	"errors"
	"strings"
	"testing"

	"github.com/mbriggs/grail/examples/once/opengraph"
)

func TestLinkPreview(t *testing.T) {
	ctx := t.Context()
	db, _ := presenceDB(t)
	const href = "https://news.example/post"
	card, err := PreviewLink(ctx, db, "chat.example", opengraph.Preview{Title: "Read <this>", Description: "Details", URL: href, Image: "https://chat.example/secret"})
	if err != nil || card.Image != "" {
		t.Fatal(card, err)
	}
	tag := `<action-text-attachment sgid="` + card.SGID + `" content="impostor"><b>fake</b></action-text-attachment>`
	source := `<p><a href="` + href + `">` + href + `</a></p>` + tag
	render := func(p Post) ([]byte, error) { return []byte(p.Body.HTML), nil }
	if _, err := Publish(ctx, db, 1, 1, strings.Replace(source, card.SGID, card.SGID+"x", 1), "bad", render); !errors.Is(err, ErrBody) {
		t.Fatal(err)
	}
	live, err := Publish(ctx, db, 1, 1, source, "link", render)
	if err != nil || string(live) != string(card.Content) || !strings.Contains(string(live), "Read &lt;this&gt;") {
		t.Fatal(string(live), err)
	}
	ref := MessageRef{Room: 1, Viewer: 1, ID: 1}
	detail, err := ref.Find(ctx, db)
	if err != nil || detail.Post.Body.Text != href || !strings.Contains(detail.Editor, card.SGID) || strings.Contains(detail.Editor, "impostor") {
		t.Fatal(detail, err)
	}
	edited, err := ref.Update(ctx, db, "Comment "+detail.Editor, render)
	if err != nil || !strings.Contains(string(edited), "Comment") || !strings.Contains(string(edited), href+"</a>") || !strings.Contains(string(edited), string(card.Content)) {
		t.Fatal(string(edited), err)
	}
}
