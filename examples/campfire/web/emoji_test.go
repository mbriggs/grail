package web_test

import (
	"bytes"
	"errors"
	stdhtml "html"
	"image"
	"image/color"
	"image/gif"
	"image/png"
	"net/url"
	"os"
	"strconv"
	"strings"
	"testing"

	"github.com/mbriggs/grail/examples/campfire/accounts"
	"github.com/mbriggs/grail/examples/campfire/chat"
	"github.com/mbriggs/grail/examples/campfire/internal/testapp"
	"github.com/mbriggs/grail/examples/campfire/web"
	"github.com/mbriggs/grail/examples/campfire/web/controllers"
	"github.com/mbriggs/grail/record/sqlite"
	"github.com/mbriggs/grail/web/webtest"
)

func TestCustomEmoji(t *testing.T) {
	t.Parallel()
	ctx := t.Context()
	db := testapp.Database(t)
	records := sqlite.Wrap(db)
	app, err := web.Routes(records)
	if err != nil {
		t.Fatal(err)
	}
	token, err := accounts.SetUp(ctx, records, accounts.Registration{Name: "Ada", Email: "ada@example.org", Password: "correct horse"})
	if err != nil {
		t.Fatal(err)
	}
	const origin = "https://campfire.example"
	const path = "/account/custom_emojis"
	admin := webtest.New(t, app, origin)
	admin.SetSession(controllers.SessionCookie, token)
	member := webtest.New(t, app, "http://campfire.example")
	member.SetSession(controllers.SessionCookie, signInForTest(t, db))
	csrf := func(client *webtest.Session) string { return client.GetToken("/users/me/profile") }
	upload := func(client *webtest.Session, name string, data []byte, accept string, status int) string {
		t.Helper()
		fields := url.Values{"authenticity_token": {csrf(client)}, "custom_emoji[name]": {name}, "custom_emoji[creator_id]": {"1"}}
		r := webtest.Multipart(t, path, fields, webtest.File{Field: "custom_emoji[image]", Name: "photo.jpg", Data: data})
		r.Header.Set("Accept", accept)
		w := client.Do(r, status)
		if status == 302 && w.Header().Get("Location") != path {
			t.Fatal(w.Header())
		}
		if status == 422 && !strings.HasPrefix(w.Header().Get("Content-Type"), accept) {
			t.Fatal(w.Header())
		}
		return w.Body.String()
	}
	remove := func(client *webtest.Session, urlPath string, status int) {
		t.Helper()
		client.Post(urlPath, url.Values{"authenticity_token": {csrf(client)}, "_method": {"DELETE"}}, status)
	}
	if !strings.Contains(member.Get(path, 200).Body.String(), "Add one above") {
		t.Fatal("no instructions")
	}
	icon, err := os.ReadFile("assets/campfire-icon.png")
	if err != nil {
		t.Fatal(err)
	}
	oversized, err := os.ReadFile("testdata/oversized.png")
	if err != nil {
		t.Fatal(err)
	}
	const html = "text/html"
	const stream = "text/vnd.turbo-stream.html"
	for _, bad := range [][]byte{nil, []byte("<svg/>"), icon[:40], oversized, make([]byte, chat.EmojiLimit+1)} {
		body := upload(member, "wave", bad, html, 422)
		if !strings.Contains(body, "Use a") || strings.Count(body, `data-error="type" hidden`)+strings.Count(body, `data-error="size" hidden`) != 1 {
			t.Fatal("expected exactly one visible image error")
		}
	}
	for _, bad := range []string{"", "two words", "é", "123456789012345", "x\x00y"} {
		if !strings.Contains(upload(member, bad, icon, stream, 422), "Use up to 14") {
			t.Fatal("no name error", bad)
		}
	}
	upload(member, " :Wa:ve_+-: ", icon, html, 302)
	list, err := chat.Emojis(ctx, records, 2)
	if err != nil || len(list) != 1 || list[0].Shortcode() != ":wave_+-:" || !list[0].Removable {
		t.Fatal(list, err)
	}
	for _, accept := range []string{html, stream} {
		body := upload(member, "WAVE_+-", icon, accept, 422)
		if !strings.Contains(body, "That name is taken") || strings.Contains(body, "<turbo-stream") != (accept == stream) {
			t.Fatal("wrong emoji controls or error markup")
		}
	}
	guest := admin.NewSession()
	guest.Get(path+"/1", 302)
	guest.Get(path+"/bad", 302)
	member.Get(path+"/bad?id=1", 404)
	remove(member, path+"/bad?id=1", 404)
	const picker = "/autocompletable/custom_emojis?filter=WAVE"
	guest.Get(picker, 302)
	prompt := stdhtml.UnescapeString(member.Get(picker, 200).Body.String())
	for _, part := range []string{`search="wave_+-"`, `sgid="emoji.`, `<template type="text">:wave_+-:</template>`, `alt=":wave_+-:"`, `class="for-screen-reader"`} {
		if !strings.Contains(prompt, part) {
			t.Fatalf("missing %s in %s", part, prompt)
		}
	}
	w := admin.Get(path+"/1", 200)
	cfg, err := png.DecodeConfig(w.Body)
	if err != nil || cfg.Width > 128 || cfg.Height != 128 || w.Header().Get("Content-Type") != "image/png" {
		t.Fatal(cfg, err, w.Header())
	}
	policy := url.Values{"authenticity_token": {csrf(admin)}, "_method": {"PATCH"}, "account[restrict_custom_emoji_to_administrators]": {"0", "1"}}
	admin.Post("/account", policy, 302)
	upload(member, "new", icon, html, 403)
	if addEmojiErr := chat.AddEmoji(ctx, records, 2, "spoof", icon); !errors.Is(addEmojiErr, accounts.ErrForbidden) {
		t.Fatal(addEmojiErr)
	}
	frame := image.NewPaletted(image.Rect(0, 0, 2, 2), color.Palette{color.Black, color.White})
	var data bytes.Buffer
	if encodeAllErr := gif.EncodeAll(&data, &gif.GIF{Image: []*image.Paletted{frame, frame}, Delay: []int{1, 2}}); encodeAllErr != nil {
		t.Fatal(encodeAllErr)
	}
	upload(admin, "12345678901234", data.Bytes(), html, 302)
	entries, err := chat.Emojis(ctx, records, 2)
	if err != nil || len(entries) != 2 || entries[0].Removable || entries[0].Name != "12345678901234" {
		t.Fatal(entries, err)
	}
	imagePath := "/account/custom_emojis/" + strconv.FormatInt(entries[0].ID, 10)
	if !bytes.Equal(member.Get(imagePath, 200).Body.Bytes(), data.Bytes()) {
		t.Fatal("animation lost")
	}
	body := stdhtml.UnescapeString(member.Get(path, 200).Body.String())
	if strings.Contains(body, "add-emoji") || strings.Contains(body, "Remove :123") || !strings.Contains(body, "Remove :wave_+-:") {
		t.Fatal("wrong emoji controls or error markup")
	}
	remove(member, imagePath, 403)
	remove(member, path+"/1", 302)
	member.Get(path+"/1", 404)
	remove(admin, imagePath, 302)
	if !strings.Contains(member.Get(path, 200).Body.String(), "Only admins can add them") {
		t.Fatal("missing restriction")
	}
}

func TestEmojiPicker(t *testing.T) {
	t.Parallel()
	db, token, _ := twoReaders(t)
	if _, err := db.ExecContext(t.Context(), `INSERT INTO custom_emojis(name,image,content_type) VALUES
 ('basecamp',x'01','image/png'),('campfire',x'02','image/png');
 WITH RECURSIVE n(i) AS (VALUES(1) UNION ALL SELECT i+1 FROM n WHERE i<20)
 INSERT INTO custom_emojis(name,image,content_type) SELECT 'wave'||i,x'03','image/png' FROM n`); err != nil {
		t.Fatal(err)
	}
	app, err := web.Routes(sqlite.Wrap(db))
	if err != nil {
		t.Fatal(err)
	}
	client := signedIn(t, app, token)
	const path = "/autocompletable/custom_emojis"
	if n := strings.Count(client.Get(path, 200).Body.String(), "<lexxy-prompt-item"); n != 20 {
		t.Fatalf("expected 20 suggestions, got %d", n)
	}
	body := client.Get(path+"?filter=CAMP", 200).Body.String()
	first := strings.Index(body, `search="campfire"`)
	if strings.Count(body, "<lexxy-prompt-item") != 2 || first < 0 || strings.Index(body, `search="basecamp"`) < first {
		t.Fatalf("expected campfire before basecamp in %s", body)
	}
}

func TestEmojiNameRace(t *testing.T) {
	t.Parallel()
	ctx := t.Context()
	db := testapp.Database(t)
	records := sqlite.Wrap(db)
	db.SetMaxOpenConns(4)
	if _, err := accounts.SetUp(ctx, records, accounts.Registration{Name: "Ada", Email: "ada@example.org", Password: "correct horse"}); err != nil {
		t.Fatal(err)
	}
	icon, err := os.ReadFile("assets/app-icon-192.png")
	if err != nil {
		t.Fatal(err)
	}
	start := make(chan struct{})
	results := make(chan error, 4)
	for _, name := range []string{"wave", ":Wave:", "wa:ve", " WAVE "} {
		go func() {
			<-start
			results <- chat.AddEmoji(ctx, records, 1, name, icon)
		}()
	}
	close(start)
	var winners int
	for range 4 {
		switch err := <-results; {
		case err == nil:
			winners++
		case errors.Is(err, chat.ErrEmojiTaken):
		default:
			t.Error(err)
		}
	}
	if winners != 1 {
		t.Fatalf("%d successful inserts", winners)
	}
	if _, err := db.ExecContext(t.Context(), `CREATE TRIGGER audit BEFORE INSERT ON custom_emojis BEGIN SELECT RAISE(ABORT,'audit failed'); END`); err != nil {
		t.Fatal(err)
	}
	if err := chat.AddEmoji(ctx, records, 1, "other", icon); err == nil || errors.Is(err, chat.ErrEmojiTaken) {
		t.Fatal("masked unrelated database failure", err)
	}
}
