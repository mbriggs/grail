package web_test

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"regexp"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/mbriggs/grail/actioncable"
	"github.com/mbriggs/grail/cable"
	"github.com/mbriggs/grail/examples/once/domain"
	"github.com/mbriggs/grail/examples/once/web"
	"github.com/mbriggs/grail/testdb"
	"github.com/mbriggs/grail/web/webtest"
)

func TestMessageDelivery(t *testing.T) {
	db := testdb.SQLite(t, os.DirFS("../db/migrate"))
	app, err := web.Routes(db)
	if err != nil {
		t.Fatal(err)
	}
	token, err := domain.SetUp(t.Context(), db, domain.Registration{Name: "Ada", Email: "ada@example.org", Password: "secret123456"})
	if err != nil {
		t.Fatal(err)
	}
	const origin = "http://campfire.example"
	client := webtest.New(t, app, origin)
	cookie := &http.Cookie{Name: "session_token", Value: token}
	client.SetCookie(cookie)
	page := client.Get("/rooms/1", 200)
	matches := regexp.MustCompile(`data-stream="([^"]+)"`).FindStringSubmatch(page.Body.String())
	if len(matches) != 2 {
		t.Fatal("missing signed stream")
	}
	req := httptest.NewRequest("GET", origin+"/cable", nil)
	req.AddCookie(cookie)
	conn, err := app.Sockets.Connect(req)
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Remote.Close()
	subscribe := conn.Channels["RoomMessagesChannel"]
	ident, _ := json.Marshal(map[string]string{"signed_stream_name": matches[1]})
	for _, raw := range []string{`{}`, `{"signed_stream_name":1}`, `{"signed_stream_name":"` + matches[1] + `x"}`} {
		if _, err := subscribe(t.Context(), json.RawMessage(raw)); !errors.Is(err, actioncable.ErrReject) {
			t.Fatalf("invalid stream: %v", err)
		}
	}
	channel, err := subscribe(t.Context(), ident)
	if err != nil {
		t.Fatal(err)
	}
	defer channel.Close()
	second, err := subscribe(t.Context(), ident)
	if err != nil {
		t.Fatal(err)
	}
	defer second.Close()
	for _, fields := range []url.Values{
		{"message[client_message_id]": {"1"}},
		{"message[body]": {"Hi", "again"}},
		{"message[body]": {"Hi"}, "message[client_message_id]": {"1", "2"}},
	} {
		fields.Set("authenticity_token", webtest.Token(t, page))
		client.Post("/rooms/1/messages", fields, 400)
	}
	post := func(status int) *httptest.ResponseRecorder {
		fields := url.Values{"authenticity_token": {webtest.Token(t, page)}, "message[body]": {"<strong>Hi</strong><script>bad()</script>"}, "message[client_message_id]": {"123"}}
		r := httptest.NewRequest("POST", "/rooms/1/messages", strings.NewReader(fields.Encode()))
		r.Header.Set("Content-Type", "application/x-www-form-urlencoded")
		r.Header.Set("Accept", "text/vnd.turbo-stream.html")
		return client.Do(r, status)
	}
	if _, err := db.Exec("CREATE TRIGGER fail BEFORE INSERT ON grail_cable_messages BEGIN SELECT RAISE(ABORT,'broadcast failure'); END"); err != nil {
		t.Fatal(err)
	}
	post(500)
	if ok, err := domain.Messages.Exists(t.Context(), db); ok || err != nil {
		t.Fatalf("message survived: %v, %v", ok, err)
	}
	if _, err := db.Exec("DROP TRIGGER fail"); err != nil {
		t.Fatal(err)
	}
	reply := post(200)
	payload := reply.Body.Bytes()
	events, err := (cable.SQLite{DB: db}).Read(t.Context(), domain.Topic(1), 0, 2)
	if err != nil || len(events) != 1 || !bytes.Equal(events[0].Payload, payload) {
		t.Fatalf("broadcast differs: %v", err)
	}
	if !bytes.Contains(payload, []byte("<strong>Hi</strong>")) || bytes.Contains(payload, []byte("bad()")) || bytes.Contains(payload, []byte("authenticity_token")) {
		t.Fatal("unexpected markup", reply.Body.String())
	}
	// The channel is already open and the event committed. Revoke before
	// the producer reads the event. Neither replay nor resubscribe may leak it.
	if _, err := db.Exec("DELETE FROM memberships"); err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(t.Context(), 3*time.Second)
	defer cancel()
	err = channel.Stream(ctx, func(context.Context, any) error { return errors.New("delivered after revocation") })
	if !errors.Is(err, actioncable.ErrReject) {
		t.Fatal(err)
	}
	if _, err := subscribe(ctx, ident); !errors.Is(err, actioncable.ErrReject) {
		t.Fatal(err)
	}
	client.Get("/rooms/1", 404)
	post(404)
	if _, err := db.Exec("INSERT INTO memberships(user_id,room_id,involvement) VALUES(1,1,'mentions')"); err != nil {
		t.Fatal(err)
	}
	if err := domain.SignOut(ctx, db, token, ""); err != nil {
		t.Fatal(err)
	}
	if msg, err := conn.Remote.Next(ctx); err != nil || string(msg.Payload) != `{"type":"disconnect","reconnect":true}` {
		t.Fatalf("logout command = %s, %v", msg.Payload, err)
	}
	if err := second.Stream(ctx, func(context.Context, any) error { return errors.New("delivered after logout") }); !errors.Is(err, actioncable.ErrUnauthorized) {
		t.Fatal(err)
	}
	if err := conn.Check(ctx); !errors.Is(err, actioncable.ErrUnauthorized) {
		t.Fatal(err)
	}
}

func TestMessageAdministration(t *testing.T) {
	ctx := t.Context()
	db := testdb.SQLite(t, os.DirFS("../db/migrate"))
	app, err := web.Routes(db)
	if err != nil {
		t.Fatal(err)
	}
	client := func(token string, err error) *webtest.Session {
		t.Helper()
		if err != nil {
			t.Fatal(err)
		}
		s := webtest.New(t, app, "http://campfire.example")
		s.SetCookie(&http.Cookie{Name: "session_token", Value: token})
		return s
	}
	admin := client(domain.SetUp(ctx, db, domain.Registration{Name: "Ada", Email: "ada@example.org", Password: "secret123456"}))
	invite, err := domain.Invitations.Find(ctx, db, 1)
	if err != nil {
		t.Fatal(err)
	}
	var appInvite domain.InvitationsByMail
	join := func(name string) *webtest.Session {
		return client(appInvite.Join(ctx, db, invite.Code, "", domain.Registration{Name: name, Email: name + "@example.org", Password: "secret123456"}))
	}
	author, reader := join("grace"), join("pat")
	const path = "/rooms/1/messages/1"
	write := func(s *webtest.Session, method, target, body string, want int) {
		t.Helper()
		fields := url.Values{"authenticity_token": {webtest.Token(t, s.Get("/rooms/1", 200))}, "message[body]": {body}}
		if method != "POST" {
			fields.Set("_method", method)
		}
		s.Post(target, fields, want)
	}
	write(author, "POST", "/rooms/1/messages", "original", 303)
	reader.Get(path, 200)
	reader.Get(path+"/edit", 403)
	author.Get(path+"/edit", 200)
	admin.Get(path+"/edit", 200)
	admin.Get("/rooms/2/messages/1", 404)
	for _, method := range []string{"PATCH", "DELETE"} {
		write(reader, method, path, "denied", 403)
	}
	write(author, "PATCH", path, "  ", 422)
	exec := func(q string) {
		t.Helper()
		if _, err := db.Exec(q); err != nil {
			t.Fatal(err)
		}
	}
	exec("CREATE TRIGGER fail BEFORE INSERT ON grail_cable_messages BEGIN SELECT RAISE(ABORT,'broadcast failure'); END")
	write(author, "PATCH", path, "lost", 500)
	write(admin, "DELETE", path, "", 500)
	exec("DROP TRIGGER fail")
	check := func(want string) {
		t.Helper()
		post, err := domain.Messages.Find(ctx, db, 1)
		if err != nil || post.Body != want {
			t.Fatalf("message = %q, %v", post.Body, err)
		}
	}
	check("original")
	// A stream-only request cannot replace the whole editor frame. Reject
	// it before writing, and distinguish the same request outside a frame.
	edit := func(frame string, want int) []byte {
		t.Helper()
		fields := url.Values{"authenticity_token": {webtest.Token(t, author.Get("/rooms/1", 200))}, "message[body]": {"stream edit"}}
		r := httptest.NewRequest("PATCH", path, strings.NewReader(fields.Encode()))
		r.Header.Set("Content-Type", "application/x-www-form-urlencoded")
		r.Header.Set("Accept", "text/vnd.turbo-stream.html")
		if frame != "" {
			r.Header.Set("Turbo-Frame", frame)
		}
		w := author.Do(r, want)
		vary := w.Result().Header.Values("Vary")
		if !slices.Contains(vary, "Accept") || !slices.Contains(vary, "Turbo-Frame") {
			t.Fatal(vary)
		}
		return w.Body.Bytes()
	}
	edit("edit_message_1", 406)
	check("original")
	stream := edit("", 200)
	check("stream edit")
	write(author, "PUT", path, "edited<script>bad()</script>", 302)
	check("edited")
	write(admin, "PATCH", path, "moderated", 302)
	check("moderated")
	exec("DELETE FROM memberships WHERE user_id=2")
	author.Get(path, 404)
	write(admin, "DELETE", path, "", 303)
	reader.Get(path, 404)
	events, err := (cable.SQLite{DB: db}).Read(ctx, domain.Topic(1), 0, 10)
	if err != nil || len(events) != 5 {
		t.Fatalf("events=%d, %v", len(events), err)
	}
	if !bytes.Equal(events[1].Payload, stream) || !bytes.Contains(stream, []byte("stream edit")) {
		t.Fatal("edit response differs from broadcast")
	}
	for i, action := range []string{"append", "replace", "replace", "replace", "remove"} {
		payload := string(events[i].Payload)
		if !strings.Contains(payload, `action="`+action+`"`) || strings.Contains(payload, "authenticity_token") {
			t.Fatal(payload)
		}
	}
}

func TestSidebarIdentity(t *testing.T) {
	ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
	defer cancel()
	db := testdb.SQLite(t, os.DirFS("../db/migrate"))
	app, err := web.Routes(db)
	if err != nil {
		t.Fatal(err)
	}
	token, err := domain.SetUp(ctx, db, domain.Registration{Name: "Ada", Email: "ada@example.org", Password: "secret123456"})
	if err != nil {
		t.Fatal(err)
	}
	req := httptest.NewRequestWithContext(ctx, "GET", "/cable", nil)
	req.AddCookie(&http.Cookie{Name: "session_token", Value: token})
	conn, err := app.Sockets.Connect(req)
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Remote.Close()
	subscribe := conn.Channels["SidebarChannel"]
	ident := json.RawMessage(`{"channel":"SidebarChannel","user_id":2,"topic":"user:2:rooms"}`)
	sub, err := subscribe(ctx, ident)
	if err != nil {
		t.Fatal(err)
	}
	defer sub.Close()
	log := cable.SQLite{DB: db}
	if err := log.BroadcastBatch(ctx, []cable.Broadcast{
		{Topic: domain.DirectoryTopic(2), Payload: []byte("another user")},
		{Topic: domain.DirectoryTopic(1), Payload: []byte("own")},
	}); err != nil {
		t.Fatal(err)
	}
	stop := errors.New("first delivery")
	err = sub.Stream(ctx, func(_ context.Context, data any) error {
		if data != "own" {
			t.Fatalf("cross-user delivery: %v", data)
		}
		return stop
	})
	if !errors.Is(err, stop) {
		t.Fatal(err)
	}
	if err := domain.SignOut(ctx, db, token, ""); err != nil {
		t.Fatal(err)
	}
	if _, err := subscribe(ctx, ident); !errors.Is(err, actioncable.ErrUnauthorized) {
		t.Fatal("accepted stale session", err)
	}
}

func TestMentionPicker(t *testing.T) {
	db := testdb.SQLite(t, os.DirFS("../db/migrate"))
	token, err := domain.SetUp(t.Context(), db, domain.Registration{Name: "<em>Давид</em>", Email: "d@example.org", Password: "secret"})
	if err != nil {
		t.Fatal(err)
	}
	open := func() *webtest.Session {
		t.Helper()
		app, err := web.Routes(db)
		if err != nil {
			t.Fatal(err)
		}
		return webtest.New(t, app, "http://campfire.example")
	}
	const path = "/rooms/1/mentions"
	guest := open()
	guest.Get(path, 302)
	cookie := &http.Cookie{Name: "session_token", Value: token}
	guest.SetCookie(cookie)
	guest.Get("/rooms/bad/mentions", 404)
	guest.Get("/rooms/2/mentions", 404)
	if body := guest.Get(path+"?filter=absent", 200).Body.String(); strings.TrimSpace(body) != "" {
		t.Fatal(body)
	}
	body := guest.Get(path+"?filter="+url.QueryEscape("дав"), 200).Body.String()
	if !strings.HasPrefix(strings.TrimSpace(body), "<lexxy-prompt-item ") || !strings.Contains(body, "&lt;em&gt;Давид&lt;/em&gt;") || strings.Contains(body, "<em>") {
		t.Fatal(body)
	}
	match := regexp.MustCompile(`sgid="([^"]+)"`).FindStringSubmatch(body)
	if match == nil {
		t.Fatal(body)
	}
	// Rebooting rotates stream and flash secrets. Mention identities must survive.
	restarted := open()
	restarted.SetCookie(cookie)
	page := restarted.Get("/rooms/1", 200)
	fields := url.Values{"authenticity_token": {webtest.Token(t, page)}, "message[body]": {`<action-text-attachment sgid="` + match[1] + `" content="forged"></action-text-attachment>`}}
	restarted.Post("/rooms/1/messages", fields, 303)
	shown := restarted.Get("/rooms/1", 200).Body.String()
	if !strings.Contains(shown, `<span class="mention">&lt;em&gt;Давид&lt;/em&gt;</span>`) || strings.Contains(shown, match[1]) || strings.Contains(shown, "forged") {
		t.Fatal(shown)
	}
	if _, err := db.Exec("DELETE FROM memberships WHERE user_id=1"); err != nil {
		t.Fatal(err)
	}
	restarted.Get(path, 404)
}

func BenchmarkMentionPicker(b *testing.B) {
	db := testdb.SQLite(b, os.DirFS("../db/migrate"))
	token, err := domain.SetUp(b.Context(), db, domain.Registration{Name: "Ada", Email: "ada@example.org", Password: "secret"})
	if err != nil {
		b.Fatal(err)
	}
	app, err := web.Routes(db)
	if err != nil {
		b.Fatal(err)
	}
	for _, name := range []string{"match", "denied"} {
		b.Run(name, func(b *testing.B) {
			client := webtest.New(b, app, "http://campfire.example")
			client.SetCookie(&http.Cookie{Name: "session_token", Value: token})
			path, want := "/rooms/1/mentions?filter=ada", 200
			if name == "denied" {
				path, want = "/rooms/2/mentions", 404
			}
			b.ReportAllocs()
			for b.Loop() {
				w := client.Get(path, want)
				if bytes.Contains(w.Body.Bytes(), []byte("lexxy-prompt-item")) != (want == 200) {
					b.Fatal(w.Body.String())
				}
			}
		})
	}
}

func TestTypingIdentity(t *testing.T) {
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()
	db := testdb.SQLite(t, os.DirFS("../db/migrate"))
	app, err := web.Routes(db)
	if err != nil {
		t.Fatal(err)
	}
	token, err := domain.SetUp(ctx, db, domain.Registration{Name: "Ada", Email: "ada@example.org", Password: "secret123456"})
	if err != nil {
		t.Fatal(err)
	}
	req := httptest.NewRequestWithContext(ctx, "GET", "/cable", nil)
	req.AddCookie(&http.Cookie{Name: "session_token", Value: token})
	conn, err := app.Sockets.Connect(req)
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Remote.Close()
	subscribe := conn.Channels["TypingNotificationsChannel"]
	for _, v := range []string{`{}`, `{"room_id":0}`, `{"room_id":2}`} {
		if _, err := subscribe(ctx, json.RawMessage(v)); !errors.Is(err, actioncable.ErrReject) {
			t.Fatalf("accepted %s: %v", v, err)
		}
	}
	ch, err := subscribe(ctx, json.RawMessage(`{"room_id":1}`))
	if err != nil {
		t.Fatal(err)
	}
	defer ch.Close()
	reader, err := subscribe(ctx, json.RawMessage(`{"room_id":1}`))
	if err != nil {
		t.Fatal(err)
	}
	defer reader.Close()
	forged := json.RawMessage(`{"user":{"id":2,"name":"Pat"},"room_id":2,"action":"stop"}`)
	if _, err := ch.Actions["start"](ctx, forged); err != nil {
		t.Fatal(err)
	}
	stop := errors.New("received typing event")
	err = reader.Stream(ctx, func(_ context.Context, data any) error {
		raw, ok := data.(json.RawMessage)
		if !ok || string(raw) != `{"action":"start","user":{"id":1,"name":"Ada"}}` {
			t.Fatalf("unexpected typing event %T %s", data, data)
		}
		return stop
	})
	if !errors.Is(err, stop) {
		t.Fatal(err)
	}
	if _, err := db.Exec("DELETE FROM memberships WHERE user_id=1"); err != nil {
		t.Fatal(err)
	}
	if _, err := ch.Actions["stop"](ctx, nil); !errors.Is(err, actioncable.ErrReject) {
		t.Fatalf("revoked sender: %v", err)
	}
	err = ch.Stream(ctx, func(context.Context, any) error { return errors.New("delivered after revocation") })
	if !errors.Is(err, actioncable.ErrReject) {
		t.Fatalf("revoked reader: %v", err)
	}
	log := cable.SQLite{DB: db}
	events, err := log.Read(ctx, domain.TypingTopic(1), 0, 2)
	if err != nil || len(events) != 1 {
		t.Fatalf("events %v, %v", events, err)
	}
	if err := domain.SignOut(ctx, db, token, ""); err != nil {
		t.Fatal(err)
	}
	if _, err := ch.Actions["start"](ctx, nil); !errors.Is(err, actioncable.ErrUnauthorized) {
		t.Fatalf("expired sender: %v", err)
	}
}

func TestPresenceIdentity(t *testing.T) {
	db, token, _ := twoReaders(t)
	app, err := web.Routes(db)
	if err != nil {
		t.Fatal(err)
	}
	ctx := t.Context()
	req := httptest.NewRequestWithContext(ctx, "GET", "/cable", nil)
	req.AddCookie(&http.Cookie{Name: "session_token", Value: token})
	conn, err := app.Sockets.Connect(req)
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Remote.Close()
	subscribe := conn.Channels["PresenceChannel"]
	for _, raw := range []string{`{}`, `{"room_id":"1"}`, `{"room_id":3}`} {
		if _, err := subscribe(ctx, json.RawMessage(raw)); !errors.Is(err, actioncable.ErrReject) {
			t.Fatalf("subscription %s: %v", raw, err)
		}
	}
	ident := json.RawMessage(`{"room_id":1,"user_id":2}`)
	tab, err := subscribe(ctx, ident)
	if err != nil {
		t.Fatal(err)
	}
	defer tab.Close()
	other, err := subscribe(ctx, ident)
	if err != nil {
		t.Fatal(err)
	}
	defer other.Close()
	if _, err := tab.Actions["absent"](ctx, json.RawMessage(`{"room_id":2,"visit_id":2}`)); err != nil {
		t.Fatal(err)
	}
	var id, user, room int64
	if err := db.QueryRow("SELECT id,user_id,room_id FROM visits WHERE present_until IS NOT NULL").Scan(&id, &user, &room); err != nil || id != 2 || user != 1 || room != 1 {
		t.Fatalf("remaining visit %d user %d room %d: %v", id, user, room, err)
	}
	if _, err := db.Exec("DELETE FROM memberships WHERE user_id=1 AND room_id=1"); err != nil {
		t.Fatal(err)
	}
	for _, action := range []string{"present", "refresh"} {
		if _, err := other.Actions[action](ctx, nil); !errors.Is(err, actioncable.ErrReject) {
			t.Fatalf("revoked %s: %v", action, err)
		}
	}
	if _, err := subscribe(ctx, ident); !errors.Is(err, actioncable.ErrReject) {
		t.Fatalf("revoked subscription: %v", err)
	}
}
