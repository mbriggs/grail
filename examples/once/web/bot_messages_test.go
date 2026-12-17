package web_test

import (
	"bytes"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/mbriggs/grail/examples/once/domain"
	"github.com/mbriggs/grail/examples/once/web"
	"github.com/mbriggs/grail/web/webtest"
)

func TestBotMessages(t *testing.T) {
	t.Setenv("MAX_ATTACHMENT_SIZE", "10 KB")
	db, admin, _ := twoReaders(t)
	ctx := t.Context()
	if err := domain.CreateBot(ctx, db, 1, domain.BotEdit{Name: "Bender"}); err != nil {
		t.Fatal(err)
	}
	bot, err := domain.BotCredentials.Find(ctx, db, 3)
	if err != nil {
		t.Fatal(err)
	}
	app, err := web.Routes(db)
	if err != nil {
		t.Fatal(err)
	}
	const origin = "http://campfire.example"
	client := webtest.New(t, app, origin)
	client.SetCookie(&http.Cookie{Name: "session_token", Value: admin})
	const api = "/rooms/1/bot/messages"
	path := "/rooms/1/" + bot.Key() + "/messages"
	post := func(path, auth, body string, code int) *httptest.ResponseRecorder {
		t.Helper()
		r := httptest.NewRequest("POST", path, strings.NewReader(body))
		r.Header.Set("Content-Type", "application/x-www-form-urlencoded")
		if auth != "" {
			r.Header.Set("Authorization", auth)
		}
		return client.Do(r, code)
	}
	post(api, "", "no cookie fallback", 303)
	post(api+"?bot_key="+bot.Key(), "", "no query credentials", 303)
	post("/rooms/1/2-/messages", "", "human", 303)
	post(path, "", " ", 422)
	post(path, "", "invalid\xff", 400)
	post(path, "", strings.Repeat("!", 65537), 400)
	post("/rooms/1/messages", "Bearer "+bot.Key(), "no browser bypass", 403)
	for i, input := range []struct{ path, auth string }{
		{path, ""}, {api, "Bearer " + bot.Key()}, {path, "Bearer unrelated"}, {api, `Token token="` + bot.Key() + `"`},
	} {
		reply := post(input.path, input.auth, "Hi 👋 + %2F", 201)
		if reply.Header().Get("Location") != fmt.Sprintf("%s/rooms/1/messages/%d", origin, i+1) || reply.Header().Get("Cache-Control") != "no-store" {
			t.Fatal("unexpected location or cache policy")
		}
	}
	file := webtest.File{Field: "attachment", Name: "notice.txt", Data: bytes.Repeat([]byte("a"), 10<<10)}
	client.Do(webtest.Multipart(t, path, nil, file, file), 400)
	client.Do(webtest.Multipart(t, path, nil, file), 201)
	file.Data = append(file.Data, '!')
	for _, size := range []int{len(file.Data), 100 << 10} {
		file.Data = make([]byte, size)
		r := webtest.Multipart(t, api, nil, file)
		r.Header.Set("Authorization", "Bearer "+bot.Key())
		if got := client.Do(r, 422).Body.String(); got != "Attachment is larger than 10 KB" {
			t.Fatal(got)
		}
	}
	posts, err := (domain.History{Room: 1, Viewer: 1}).Page(ctx, db)
	if err != nil || len(posts) != 5 {
		t.Fatal(len(posts), err)
	}
	for i, p := range posts {
		if p.CreatorID != 3 || i < 4 && p.Body.Text != "Hi 👋 + %2F" || i == 4 && p.Filename != "notice.txt" {
			t.Fatalf("wrong message %d: %+v", i, p)
		}
	}
	if _, err := db.Exec("DELETE FROM memberships WHERE room_id=1 AND user_id=3"); err != nil {
		t.Fatal(err)
	}
	post(api, "Bearer "+bot.Key(), "revoked", 404)
}

type onRead struct {
	io.Reader
	before func()
}

func (r *onRead) Read(p []byte) (int, error) {
	if r.before != nil {
		r.before()
		r.before = nil
	}
	return r.Reader.Read(p)
}

func TestBotRotationDuringPost(t *testing.T) {
	db, _, _ := twoReaders(t)
	ctx := t.Context()
	if err := domain.CreateBot(ctx, db, 1, domain.BotEdit{Name: "Bender"}); err != nil {
		t.Fatal(err)
	}
	bot, err := domain.BotCredentials.Find(ctx, db, 3)
	if err != nil {
		t.Fatal(err)
	}
	app, err := web.Routes(db)
	if err != nil {
		t.Fatal(err)
	}
	body := &onRead{strings.NewReader("stale"), func() {
		if err := domain.ResetBotKey(ctx, db, 1, 3); err != nil {
			t.Fatal(err)
		}
	}}
	req := httptest.NewRequest("POST", "/rooms/1/bot/messages", body)
	req.Header.Set("Authorization", "Bearer "+bot.Key())
	webtest.New(t, app, "http://campfire.example").Do(req, 403)
	if body.before != nil {
		t.Fatal("did not read request body")
	}
	if exists, err := domain.Messages.Exists(ctx, db); err != nil || exists {
		t.Fatal("message committed after key rotation", err)
	}
}
