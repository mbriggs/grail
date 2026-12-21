package chat

import (
	"crypto/sha256"
	"fmt"
	"html/template"
	"strings"
	"testing"
	"unicode/utf8"

	"github.com/mbriggs/grail/examples/campfire/accounts"
	"github.com/mbriggs/grail/examples/campfire/internal/events"
	"github.com/mbriggs/grail/examples/campfire/internal/testapp"
	"github.com/mbriggs/grail/record/sqlite"
)

func TestLiteralEmoji(t *testing.T) {
	ctx := t.Context()
	db := testapp.Database(t)
	records := sqlite.Wrap(db)
	db.SetMaxOpenConns(1)
	if _, err := accounts.SetUp(ctx, records, accounts.Registration{Name: "Ada", Email: "ada@example.org", Password: "secret"}); err != nil {
		t.Fatal(err)
	}
	add := func() {
		t.Helper()
		if _, err := db.ExecContext(ctx, `INSERT INTO custom_emojis(name,image,content_type) VALUES('campfire',x'01','image/png')`); err != nil {
			t.Fatal(err)
		}
	}
	add()
	const literal = `<code>:campfire:</code><pre>:campfire:</pre>`
	const input = `<p>&lt;b&gt; &#58;campfire: :other:</p>` + literal
	live, err := (Draft{Body: input, ClientMessageID: "literal"}).Publish(ctx, events.Store{DB: records}, 1, 1, func(p Post) ([]byte, error) { return []byte(p.Body.Linked()), nil })
	if err != nil || strings.Count(string(live), "<img") != 1 || !strings.Contains(string(live), `&lt;b&gt; <img class="custom-emoji" src="/account/custom_emojis/1"`) || !strings.Contains(string(live), " :other:</p>"+literal) {
		t.Fatal(string(live), err)
	}
	ref := MessageRef{Room: 1, Viewer: accounts.Viewer{UserID: 1}, ID: 1}
	if removeEmojiErr := RemoveEmoji(ctx, records, 1, 1); removeEmojiErr != nil {
		t.Fatal(removeEmojiErr)
	}
	detail, err := ref.displayAndEditor(ctx, db)
	if err != nil || strings.Contains(string(detail.Post.Body.Linked()), "<img") || !strings.Contains(detail.Editor, "&lt;b&gt; :campfire: :other:") {
		t.Fatal(detail, err)
	}
	add()
	page, err := (History{Viewer: 1, Room: 1}).Page(ctx, records)
	if err != nil || len(page) != 1 || !strings.Contains(string(page[0].Body.Linked()), `src="/account/custom_emojis/2"`) || !strings.Contains(page[0].Body.Text, "<b> :campfire: :other:") {
		t.Fatal(page, err)
	}
}

// Ruby 4.0.10 String#all_emoji? accepted 2,880 scalars. Compare their
// UTF-8 bytes in code point order so substitutions also fail.
func TestEmojiScalars(t *testing.T) {
	var accepted []byte
	for r := rune(0); r <= utf8.MaxRune; r++ {
		if utf8.ValidRune(r) && onlyEmoji(string(r), nil) {
			accepted = utf8.AppendRune(accepted, r)
		}
	}
	const want = "c57a2b624b6868c77aac4c5a651dbeb555ad6b61f7a86a7ae7fd48d981822398"
	if got := fmt.Sprintf("%x", sha256.Sum256(accepted)); got != want {
		t.Fatalf("accepted %d emoji scalars, digest %s", utf8.RuneCount(accepted), got)
	}
}

func TestOnlyEmoji(t *testing.T) {
	images := map[string]template.HTML{":campfire:": "<img>"}
	for text, want := range map[string]bool{
		":campfire:": true, ":campfire: 🎉": true, "🎉": true, ":campfire: time": false, ":nope:": false, "": false,
		"😄🤘": true, "Haha! 😄🤘": false, "🔥\nmultiple lines\n💯": false, "🔥 💯": false,
		"🔥:campfire:💯": true, "🔥 :campfire: 💯": false, "❤️": true, "👍🏽": true, "👩‍💻": false, "🎉\n": false,
		":campfire: :nope:": false, ":campfire: :campfire:": true, "\u00a0:campfire:": false,
	} {
		if onlyEmoji(text, images) != want {
			t.Errorf("onlyEmoji(%q) want %t", text, want)
		}
	}
	if onlyEmoji(":campfire:", nil) {
		t.Fatal("unknown emoji enlarged")
	}
}

func TestEmojiCatalog(t *testing.T) {
	ctx := t.Context()
	db, _ := presenceDB(t)
	records := sqlite.Wrap(db)
	exec := func(query string) {
		t.Helper()
		if _, err := db.ExecContext(ctx, query); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := (Draft{Body: ":wave: :hello:", ClientMessageID: "catalog"}).Publish(ctx, events.Store{DB: records}, 1, 1, func(Post) ([]byte, error) { return nil, nil }); err != nil {
		t.Fatal(err)
	}
	check := func(want string) {
		t.Helper()
		page, err := (History{Viewer: 1, Room: 1}).Page(ctx, records)
		if err != nil || len(page) != 1 || string(page[0].Body.HTML) != want {
			t.Fatalf("want %q, got %v, %v", want, page, err)
		}
	}
	check(":wave: :hello:")
	exec("INSERT INTO custom_emojis(creator_id,name,image,content_type) VALUES(2,'wave',x'01','image/png')")
	check(string(emojiImageTag("1", ":wave:")) + " :hello:")
	exec("UPDATE custom_emojis SET name='hello'")
	check(":wave: " + string(emojiImageTag("1", ":hello:")))
	exec("DELETE FROM memberships WHERE user_id=2; DELETE FROM users WHERE id=2")
	emoji, err := CustomEmojis.Find(ctx, records, 1)
	if err != nil || emoji.CreatorID != nil {
		t.Fatal(emoji, err)
	}
	check(":wave: " + string(emojiImageTag("1", ":hello:")))
	catalog, err := Emojis(ctx, records, 1)
	if err != nil || len(catalog) != 1 || !catalog[0].Removable {
		t.Fatal(catalog, err)
	}
	if err := RemoveEmoji(ctx, records, 1, emoji.ID); err != nil {
		t.Fatal(err)
	}
	check(":wave: :hello:")
}
