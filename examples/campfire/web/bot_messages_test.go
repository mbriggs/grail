package web_test

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/mbriggs/grail/cable"
	"github.com/mbriggs/grail/examples/campfire/accounts"
	"github.com/mbriggs/grail/examples/campfire/chat"
	"github.com/mbriggs/grail/examples/campfire/web"
	"github.com/mbriggs/grail/report"
	"github.com/mbriggs/grail/web/webtest"
)

func TestBotMessages(t *testing.T) {
	t.Setenv("MAX_ATTACHMENT_SIZE", "10 KB")
	db, admin, _ := twoReaders(t)
	ctx := t.Context()
	if err := accounts.CreateBot(ctx, db, 1, accounts.BotEdit{Name: "Bender"}); err != nil {
		t.Fatal(err)
	}
	bot, err := accounts.BotCredentials.Find(ctx, db, 3)
	if err != nil {
		t.Fatal(err)
	}
	app, err := web.Routes(db)
	if err != nil {
		t.Fatal(err)
	}
	const origin = "http://campfire.example"
	client := signedIn(t, app, admin)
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
	trailing := webtest.Multipart(t, api, nil, file)
	trailing.ContentLength = -1
	trailing.Body = io.NopCloser(io.MultiReader(trailing.Body, strings.NewReader(strings.Repeat(" ", 64<<10))))
	trailing.Header.Set("Authorization", "Bearer "+bot.Key())
	if got := client.Do(trailing, 422).Body.String(); got != "Attachment is larger than 10 KB" {
		t.Fatal(got)
	}
	for _, tc := range []struct {
		size   int
		stream bool
	}{{(10 << 10) + 1, false}, {100 << 10, false}, {100 << 10, true}} {
		file.Data = make([]byte, tc.size)
		r := webtest.Multipart(t, api, nil, file)
		if tc.stream {
			r.ContentLength = -1
		} else if tc.size == 100<<10 {
			r.Body = io.NopCloser(&onRead{r.Body, func() { t.Error("read an already oversized request") }})
		}
		r.Header.Set("Authorization", "Bearer "+bot.Key())
		if got := client.Do(r, 422).Body.String(); got != "Attachment is larger than 10 KB" {
			t.Fatal(got)
		}
	}
	posts, err := (chat.History{Room: 1, Viewer: 1}).Page(ctx, db)
	if err != nil || len(posts) != 5 {
		t.Fatal(len(posts), err)
	}
	for i, p := range posts {
		if p.CreatorID != 3 || i < 4 && p.Body.Text != "Hi 👋 + %2F" || i == 4 && p.Filename != "notice.txt" {
			t.Fatalf("wrong message %d: %+v", i, p)
		}
	}
	// The same path matches a message ID on reads and a bot key on POST.
	const overlap = "/rooms/1/messages/messages"
	post(overlap, "Bearer "+bot.Key(), "From a bot", 201)
	client.Get(overlap, 404)
	client.Do(httptest.NewRequest("HEAD", overlap, nil), 404)
	if _, err := db.Exec("DELETE FROM memberships WHERE room_id=1 AND user_id=3"); err != nil {
		t.Fatal(err)
	}
	post(api, "Bearer "+bot.Key(), "revoked", 404)

	// A failed authentication query must identify the route without logging the key.
	if err := db.Close(); err != nil {
		t.Fatal(err)
	}
	var events []report.Event
	ctx = report.WithSubscriber(ctx, "capture", func(_ context.Context, e report.Event) { events = append(events, e) })
	w := client.Do(httptest.NewRequestWithContext(ctx, "GET", path, nil), 500)
	id := w.Header().Get("X-Request-ID")
	if len(events) != 1 || id == "" || events[0].Fields["request_id"] != id ||
		events[0].Fields["route"] != "GET /rooms/{room}/{bot_key}/messages" ||
		strings.Contains(fmt.Sprint(events[0].Fields), bot.Key()) || strings.Contains(w.Body.String(), bot.Key()) {
		t.Fatal("expected one correlated bot failure without credentials")
	}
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
	if err := accounts.CreateBot(ctx, db, 1, accounts.BotEdit{Name: "Bender"}); err != nil {
		t.Fatal(err)
	}
	bot, err := accounts.BotCredentials.Find(ctx, db, 3)
	if err != nil {
		t.Fatal(err)
	}
	app, err := web.Routes(db)
	if err != nil {
		t.Fatal(err)
	}
	body := &onRead{strings.NewReader("stale"), func() {
		if err := accounts.ResetBotKey(ctx, db, 1, 3); err != nil {
			t.Fatal(err)
		}
	}}
	req := httptest.NewRequest("POST", "/rooms/1/bot/messages", body)
	req.Header.Set("Authorization", "Bearer "+bot.Key())
	webtest.New(t, app, "http://campfire.example").Do(req, 403)
	if body.before != nil {
		t.Fatal("did not read request body")
	}
	if exists, err := chat.Messages.Exists(ctx, db); err != nil || exists {
		t.Fatal("message committed after key rotation", err)
	}
}

func TestBotEdits(t *testing.T) {
	t.Setenv("MAX_ATTACHMENT_SIZE", "10 KB")
	ctx := t.Context()
	db, admin, _ := twoReaders(t)
	if err := accounts.CreateBot(ctx, db, 1, accounts.BotEdit{Name: "Bender"}); err != nil {
		t.Fatal(err)
	}
	bot, err := accounts.BotCredentials.Find(ctx, db, 3)
	if err != nil {
		t.Fatal(err)
	}
	app, err := web.Routes(db)
	if err != nil {
		t.Fatal(err)
	}
	const origin = "http://campfire.example"
	client := signedIn(t, app, admin)
	const api = "/rooms/1/bot/messages"
	path := "/rooms/1/" + bot.Key() + "/messages"
	send := func(method, path, text string, code int) *httptest.ResponseRecorder {
		t.Helper()
		r := httptest.NewRequest(method, path, strings.NewReader(text))
		r.Header.Set("Authorization", "Bearer "+bot.Key())
		return client.Do(r, code)
	}
	send("POST", api, "Deploying", 201)
	if _, err := db.Exec("INSERT INTO messages(room_id,creator_id,body,client_message_id,created_at) VALUES(1,1,'unchanged','owner',1)"); err != nil {
		t.Fatal(err)
	}
	rejectUnread := func(target string, status int) {
		t.Helper()
		body := &onRead{strings.NewReader("replacement"), func() { t.Errorf("read unauthorized edit at %s", target) }}
		req := httptest.NewRequest("PATCH", api+target, body)
		req.Header.Set("Authorization", "Bearer "+bot.Key())
		client.Do(req, status)
	}
	rejectUnread("/2", 403)
	rejectUnread("/999", 404)
	for _, method := range []string{"PATCH", "DELETE"} {
		send(method, api+"/2", "foreign", 403)
		send(method, "/rooms/2/bot/messages/1", "wrong room", 404)
		send(method, api+"/999", "missing", 404)
	}
	client.Do(httptest.NewRequest("PATCH", "/rooms/1/1-/messages/2", strings.NewReader("human")), 303)
	if _, err := db.Exec("DELETE FROM memberships WHERE room_id=2 AND user_id=3"); err != nil {
		t.Fatal(err)
	}
	send("PATCH", "/rooms/2/bot/messages/1", "revoked", 404)
	send("PATCH", api+"/1", "   ", 422)
	send("PATCH", api+"/1", "bad\xff", 400)
	check := func(w *httptest.ResponseRecorder, text string) {
		t.Helper()
		var post struct {
			ID      int64
			Creator struct{ ID int64 }
			Body    struct {
				Text string `json:"plain_text"`
			}
			URL string
		}
		if err := json.Unmarshal(w.Body.Bytes(), &post); err != nil || post.ID != 1 || post.Creator.ID != 3 || post.Body.Text != text || post.URL != origin+"/rooms/1/messages/1" {
			t.Fatal(post, err)
		}
	}
	check(send("PATCH", api+"/1", "Deployed 🚀!", 200), "Deployed 🚀!")
	attach := func(name string) {
		t.Helper()
		r := webtest.Multipart(t, path+"/1", nil, webtest.File{Field: "attachment", Name: name, Data: []byte(name)})
		r.Method = "PUT"
		check(client.Do(r, 200), "Deployed 🚀!")
	}
	attach("old.txt")
	attach("new.txt")
	rejected := webtest.Multipart(t, path+"/1", nil, webtest.File{Field: "attachment", Name: "large.txt", Data: make([]byte, (10<<10)+1)})
	rejected.Method = "PATCH"
	if got := client.Do(rejected, 422).Body.String(); got != "Attachment is larger than 10 KB" {
		t.Fatal(got)
	}
	ref := chat.MessageRef{Room: 1, ID: 1, Viewer: accounts.Viewer{UserID: 1}}
	name, r, err := ref.Attachment("").File(ctx, db)
	if err != nil || name != "new.txt" {
		t.Fatal(name, err)
	}
	if b, err := io.ReadAll(r); err != nil || string(b) != "new.txt" {
		t.Fatal(string(b), err)
	}
	if rows, err := chat.SearchMessages(ctx, db, 1, "Deployed", ""); err != nil || len(rows) != 1 || rows[0].ID != 1 {
		t.Fatal(rows, err)
	}
	if _, err := db.Exec("CREATE TRIGGER offline BEFORE INSERT ON grail_cable_messages BEGIN SELECT raise(ABORT,'offline'); END"); err != nil {
		t.Fatal(err)
	}
	send("PATCH", api+"/1", "should roll back", 500)
	send("DELETE", api+"/1", "", 500)
	if _, err := db.Exec("DROP TRIGGER offline"); err != nil {
		t.Fatal(err)
	}
	if p, err := ref.Find(ctx, db); err != nil || p.Post.Body.Text != "Deployed 🚀!" || p.Post.Filename != "new.txt" {
		t.Fatal("failed broadcast committed", err)
	}
	body := &onRead{strings.NewReader("stale"), func() {
		if err := accounts.ResetBotKey(ctx, db, 1, 3); err != nil {
			t.Fatal(err)
		}
	}}
	req := httptest.NewRequest("PATCH", api+"/1", body)
	req.Header.Set("Authorization", "Bearer "+bot.Key())
	client.Do(req, 403)
	if body.before != nil {
		t.Fatal("rotation did not run")
	}
	bot, err = accounts.BotCredentials.Find(ctx, db, 3)
	if err != nil {
		t.Fatal(err)
	}
	path = "/rooms/1/" + bot.Key() + "/messages"
	client.Do(httptest.NewRequest("DELETE", path+"/1", nil), 204)
	send("DELETE", api+"/1", "", 404)
	if posts, err := (chat.History{Room: 1, Viewer: 1}).Page(ctx, db); err != nil || len(posts) != 1 || posts[0].Body.Text != "unchanged" {
		t.Fatal(posts, err)
	}
	events, err := (cable.SQLite{DB: db}).Read(ctx, chat.Topic(1), 0, 10)
	if err != nil || len(events) != 5 || !bytes.Contains(events[1].Payload, []byte("Deployed")) || !bytes.Contains(events[3].Payload, []byte("new.txt")) || !bytes.Contains(events[4].Payload, []byte(`action="remove"`)) {
		t.Fatalf("unexpected retained changes (%d): %v", len(events), err)
	}
}
