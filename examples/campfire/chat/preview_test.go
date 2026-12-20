package chat

import (
	"errors"
	"fmt"
	"html"
	"strings"
	"testing"

	"github.com/mbriggs/grail/examples/campfire/accounts"
	"github.com/mbriggs/grail/examples/campfire/opengraph"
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
	nested := `<a href="https://other.example/">Also: ` + tag + `</a>`
	bodies, err := messageBodies(ctx, db, 1, []string{nested}, "")
	if err != nil {
		t.Fatal(err)
	}
	if got := string(bodies[0].content.HTML); strings.Count(got, "<a ") != 1 || !strings.Contains(got, "Also: Read &lt;this&gt;</a>") {
		t.Fatal(got)
	}
	source := `<p><a href="` + href + `">` + href + `</a></p>` + tag
	render := func(p Post) ([]byte, error) { return []byte(p.Body.HTML), nil }
	if _, publishErr := (Draft{Body: strings.Replace(source, card.SGID, card.SGID+"x", 1), ClientMessageID: "bad"}).Publish(ctx, db, 1, 1, render); !errors.Is(publishErr, ErrBody) {
		t.Fatal(publishErr)
	}
	live, err := (Draft{Body: source, ClientMessageID: "link"}).Publish(ctx, db, 1, 1, render)
	if err != nil || string(live) != string(card.Content) || !strings.Contains(string(live), "Read &lt;this&gt;") {
		t.Fatal(string(live), err)
	}
	ref := MessageRef{Room: 1, Viewer: accounts.Viewer{UserID: 1}, ID: 1}
	detail, err := ref.displayAndEditor(ctx, db)
	if err != nil || detail.Post.Body.Text != href || !strings.Contains(detail.Editor, card.SGID) || strings.Contains(detail.Editor, "impostor") {
		t.Fatal(detail, err)
	}
	edited, err := ref.Update(ctx, db, Draft{Body: "Comment " + detail.Editor}, render)
	if err != nil || !strings.Contains(string(edited), "Comment") || !strings.Contains(string(edited), href+"</a>") || !strings.Contains(string(edited), string(card.Content)) {
		t.Fatal(string(edited), err)
	}
}

func TestArchivedPreviews(t *testing.T) {
	ctx := t.Context()
	db, _ := presenceDB(t)
	const link = "https://news.example/article"
	const before = `<p><a href="https://news.example/article">https://news.example/article</a></p>`
	const kind = "application/vnd.actiontext.opengraph-embed"
	const fields = ` filename="Post &amp; news" caption="A &lt;b&gt;caption&lt;/b&gt;" href="https://news.example/article" url="https://CHAT.example./secret"`
	const content = `<div class="og-embed"><div class="og-embed__title"><a href="https://news.example/article">Post &amp; news</a></div><div class="og-embed__description"> A &lt;b&gt;caption&lt;/b&gt; </div><div class="og-embed__image"><img src="http://chat.example/secret"></div></div>`
	render := func(p Post) ([]byte, error) { return []byte(p.Body.HTML), nil }
	for i, tag := range []string{
		`<action-text-attachment content-type="` + kind + `"` + fields + `></action-text-attachment>`,
		`<action-text-attachment content-type="` + kind + `" content="` + html.EscapeString(content) + `"></action-text-attachment>`,
		`<figure data-trix-attachment='{"contentType":"` + kind + `","filename":"Post &amp; news","href":"` + link + `","url":"https://chat.example/secret"}' data-trix-attributes='{"caption":"A &lt;b&gt;caption&lt;/b&gt;"}'></figure>`,
	} {
		input := before + tag
		if _, err := (Draft{Host: "chat.example", Body: input, ClientMessageID: "rejected"}).Publish(ctx, db, 1, 1, render); !errors.Is(err, ErrBody) {
			t.Fatal(i, "accepted unsigned submission", err)
		}
		result, err := db.ExecContext(ctx, `INSERT INTO messages(room_id,creator_id,body,client_message_id,created_at) VALUES(1,1,?,?,1)`, input, fmt.Sprintf("archive-%d", i))
		if err != nil {
			t.Fatal(err)
		}
		id, err := result.LastInsertId()
		if err != nil {
			t.Fatal(err)
		}
		ref := MessageRef{Viewer: accounts.Viewer{UserID: 1}, Room: 1, ID: id, Host: "chat.example:3000"}
		detail, err := ref.displayAndEditor(ctx, db)
		if err != nil {
			t.Fatal(err)
		}
		markup := string(detail.Post.Body.HTML)
		if !strings.Contains(markup, "Post &amp; news") || !strings.Contains(markup, "A &lt;b&gt;caption&lt;/b&gt;") || strings.Count(markup, link) != 1 || strings.Contains(markup, "secret") || !strings.Contains(detail.Editor, `sgid="preview.`) {
			t.Fatal(i, markup, detail.Editor)
		}
		page, err := (History{Viewer: 1, Room: 1, Host: ref.Host}).Page(ctx, db)
		if err != nil || page[len(page)-1].Body.HTML != detail.Post.Body.HTML {
			t.Fatal(page, err)
		}
		row, err := Messages.Find(ctx, db, id)
		if err != nil || row.Body != input {
			t.Fatal("read changed the archive", err)
		}
		if _, updateErr := ref.Update(ctx, db, Draft{Body: input}, render); !errors.Is(updateErr, ErrBody) {
			t.Fatal(i, "accepted unsigned edit", updateErr)
		}
		saved, err := ref.Update(ctx, db, Draft{Body: detail.Editor}, render)
		if err != nil || string(saved) != markup {
			t.Fatal(string(saved), err)
		}
		row, err = Messages.Find(ctx, db, id)
		if err != nil || strings.Contains(row.Body, "content-type") || !strings.Contains(row.Body, `sgid="preview.`) {
			t.Fatal(row.Body, err)
		}
	}
}
