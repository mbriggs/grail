package web_test

import (
	"bytes"
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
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
	"github.com/mbriggs/grail/examples/campfire/accounts"
	"github.com/mbriggs/grail/examples/campfire/chat"
	"github.com/mbriggs/grail/examples/campfire/internal/events"
	"github.com/mbriggs/grail/examples/campfire/internal/testapp"
	"github.com/mbriggs/grail/examples/campfire/web"
	"github.com/mbriggs/grail/examples/campfire/web/controllers"
	"github.com/mbriggs/grail/record/sqlite"
	"github.com/mbriggs/grail/report"
	grail "github.com/mbriggs/grail/web"
	"github.com/mbriggs/grail/web/webtest"
)

type testSocket struct {
	Remote *cable.Subscription
	actioncable.Connection
}

func socketFor(t testing.TB, app *web.Application, token string) testSocket {
	t.Helper()
	req := httptest.NewRequestWithContext(t.Context(), "GET", "http://campfire.example/cable", nil)
	req.AddCookie(requestCookie(string(controllers.SessionCookie), token))
	conn, err := app.Sockets.Connect(req)
	if err != nil {
		t.Fatal(err)
	}
	remote, err := conn.Remote.Subscribe(t.Context(), app.Sockets.Listener)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(remote.Close)
	return testSocket{Connection: conn, Remote: remote}
}

func signedRoom(t testing.TB, page string) string {
	t.Helper()
	matches := regexp.MustCompile(`data-stream="([^"]+)"`).FindStringSubmatch(page)
	if len(matches) != 2 {
		t.Fatal("missing signed stream")
	}
	return matches[1]
}

func streamID(name string) json.RawMessage {
	ident, _ := json.Marshal(map[string]string{"signed_stream_name": name})
	return ident
}

func checkFirstBroadcast(t *testing.T, db *sql.DB, payload []byte) {
	t.Helper()
	events, err := (cable.Log{DB: sqlite.Wrap(db)}).Read(t.Context(), chat.Topic(1), 0, 2)
	if err != nil || len(events) != 1 || !bytes.Equal(events[0].Payload, payload) {
		t.Fatalf("broadcast differs: %v", err)
	}
	if !bytes.Contains(payload, []byte(`href="/rooms/1/@1"`)) {
		t.Fatal("broadcast needs an origin-independent permalink")
	}
}

func TestMessageDelivery(t *testing.T) {
	db, token, member := roomMembers(t, "Grace")
	records := sqlite.Wrap(db)
	app, err := web.Routes(records)
	if err != nil {
		t.Fatal(err)
	}
	client := signedIn(t, app, token)
	page := client.Get("/rooms/1", 200)
	name := signedRoom(t, page.Body.String())
	ident := streamID(name)
	conn := socketFor(t, app, token)
	subscribe := conn.Channels["RoomMessagesChannel"]
	for _, raw := range []string{`{}`, `{"signed_stream_name":1}`, string(streamID(chat.Topic(1))), string(streamID(name + "x"))} {
		if _, subscribeErr := subscribe(t.Context(), json.RawMessage(raw)); !errors.Is(subscribeErr, actioncable.ErrReject) {
			t.Fatalf("invalid stream: %v", subscribeErr)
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
		fields := url.Values{
			"authenticity_token":         {webtest.Token(t, page)},
			"message[body]":              {"<strong>Hi</strong><script>bad()</script>"},
			"message[client_message_id]": {"123"},
			"message[creator_id]":        {"2"},
			"message[imported]":          {"1"},
		}
		r := webtest.Form(t, "POST", "/rooms/1/messages", fields)
		r.Header.Set("Accept", "text/vnd.turbo-stream.html")
		return client.Do(r, status)
	}
	if _, execErr := db.ExecContext(t.Context(), "CREATE TRIGGER fail BEFORE INSERT ON grail_cable_messages BEGIN SELECT RAISE(ABORT,'broadcast failure'); END"); execErr != nil {
		t.Fatal(execErr)
	}
	post(500)
	if ok, existsErr := chat.Messages.Exists(t.Context(), records); ok || existsErr != nil {
		t.Fatalf("message survived: %v, %v", ok, existsErr)
	}
	if _, execErr := db.ExecContext(t.Context(), "DROP TRIGGER fail"); execErr != nil {
		t.Fatal(execErr)
	}
	reply := post(200)
	saved, err := chat.Messages.Sole(t.Context(), records)
	if err != nil || saved.CreatorID != 1 || saved.ClientMessageID != "123" {
		t.Fatalf("creator %d, client ID %q: %v", saved.CreatorID, saved.ClientMessageID, err)
	}
	reader, err := chat.Memberships.Find(t.Context(), records, 1, 2)
	if err != nil || reader.UnreadAt == nil || *reader.UnreadAt != saved.CreatedAt {
		t.Fatalf("unexpected unread state for a browser post: %v, %v", reader.UnreadAt, err)
	}
	payload := reply.Body.Bytes()
	checkFirstBroadcast(t, db, payload)
	if !bytes.Contains(payload, []byte("<strong>Hi</strong>")) || bytes.Contains(payload, []byte("bad()")) || bytes.Contains(payload, []byte("authenticity_token")) {
		t.Fatal("unexpected markup", reply.Body.String())
	}
	// Neither the author's live card nor a member's history carries viewer state.
	history := signedIn(t, app, member).Get("/rooms/1/messages", 200)
	_, stream, opened := bytes.Cut(payload, []byte("<template>"))
	card, _, closed := bytes.Cut(stream, []byte("</template>"))
	if !opened || !closed || !bytes.Equal(bytes.TrimSpace(card), bytes.TrimSpace(history.Body.Bytes())) {
		t.Fatal("the author's broadcast differs from a member's history")
	}
	// The channel is already open and the event committed. Revoke before
	// the producer reads the event. Neither replay nor resubscribe may leak it.
	if _, execErr := db.ExecContext(t.Context(), "DELETE FROM memberships"); execErr != nil {
		t.Fatal(execErr)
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
	staleRoom(t, client, "/rooms/1")
	post(404)
	if _, err := db.ExecContext(t.Context(), "INSERT INTO memberships(user_id,room_id,involvement) VALUES(1,1,'mentions')"); err != nil {
		t.Fatal(err)
	}
	if err := accounts.SignOut(ctx, events.Store{DB: records}, token, ""); err != nil {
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

func TestClientMessageIDs(t *testing.T) {
	t.Parallel()
	db, token, _ := roomMembers(t, "Grace")
	records := sqlite.Wrap(db)
	app, err := web.Routes(records)
	if err != nil {
		t.Fatal(err)
	}
	client := signedIn(t, app, token)
	fields := url.Values{"authenticity_token": {client.GetToken("/rooms/1")}, "message[body]": {"Note"}}
	const path = "/rooms/1/messages"
	const key = "message[client_message_id]"
	for _, bad := range []string{"bad\xff", "bad\x00", strings.Repeat("é", 64) + "!"} {
		fields.Set(key, bad)
		client.Post(path, fields, 400)
	}
	id := strings.Repeat("é", 64)
	fields.Set(key, id)
	for range 2 {
		client.Post(path, fields, 303)
	}
	fields.Del(key)
	for range 2 {
		client.Post(path, fields, 303)
	}
	rows, err := chat.Messages.Order(chat.Messages.ID.Asc()).All(t.Context(), records)
	if err != nil || len(rows) != 4 {
		t.Fatal(len(rows), err)
	}
	if rows[0].ClientMessageID != id || rows[1].ClientMessageID != id {
		t.Fatal("the two posts lost their shared client ID")
	}
	a, b := rows[2].ClientMessageID, rows[3].ClientMessageID
	if a == "" || b == "" || a == b {
		t.Fatal("missing client IDs need independent defaults")
	}
}

func TestMessageAdministration(t *testing.T) {
	t.Parallel()
	ctx := t.Context()
	db := testapp.Database(t)
	records := sqlite.Wrap(db)
	app, err := web.Routes(records)
	if err != nil {
		t.Fatal(err)
	}
	client := func(token string, err error) *webtest.Session {
		t.Helper()
		if err != nil {
			t.Fatal(err)
		}
		return signedIn(t, app, token)
	}
	admin := client(accounts.SetUp(ctx, records, accounts.Registration{Name: "Ada", Email: "ada@example.org", Password: "secret123456"}))
	invite, err := accounts.Invitations.Find(ctx, records, 1)
	if err != nil {
		t.Fatal(err)
	}
	var appInvite accounts.MailLinks
	join := func(name string) *webtest.Session {
		return client(appInvite.Join(ctx, records, invite.Code, "", accounts.Registration{Name: name, Email: name + "@example.org", Password: "secret123456"}))
	}
	author, reader := join("grace"), join("pat")
	const path = "/rooms/1/messages/1"
	write := func(s *webtest.Session, method, target, body string, want int) {
		t.Helper()
		fields := url.Values{"authenticity_token": {s.GetToken("/rooms/1")}, "message[body]": {body}}
		if method != "POST" {
			fields.Set("_method", method)
		}
		result := s.Post(target, fields, want)
		if to := result.Header().Get("Location"); want == 302 && to != target {
			t.Fatalf("%s edit redirected to %q, want %q", method, to, target)
		}
	}
	write(author, "POST", "/rooms/1/messages", "original", 303)
	reader.Get(path, 200)
	reader.Get(path+"?room=999&id=999", 200)
	for _, malformed := range []string{"/rooms/bad/messages/1", "/rooms/1/messages/bad"} {
		reader.Get(malformed+"?room=1&id=1", 404)
	}
	// Authentication runs before interpreting resource IDs. Neither a valid
	// user nor a valid message ID establishes membership of the requested room.
	const invalidEdit = "/rooms/bad/messages/bad/edit"
	webtest.New(t, app, "http://campfire.example").Get(invalidEdit, 302)
	signedIn(t, app, "expired").Get(invalidEdit, 302)
	author.Get(invalidEdit, 404)
	for _, target := range []string{"/rooms/0/messages/1", "/rooms/1/messages/-1", "/rooms/2/messages/1", "/rooms/1/messages/2"} {
		author.Get(target+"/edit", 404)
	}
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
		if _, execErr := db.ExecContext(t.Context(), q); execErr != nil {
			t.Fatal(execErr)
		}
	}
	exec("CREATE TRIGGER fail BEFORE INSERT ON grail_cable_messages BEGIN SELECT RAISE(ABORT,'broadcast failure'); END")
	write(author, "PATCH", path, "lost", 500)
	write(admin, "DELETE", path, "", 500)
	exec("DROP TRIGGER fail")
	check := func(want string) {
		t.Helper()
		post, findErr := chat.Messages.Find(ctx, records, 1)
		if findErr != nil || post.Body != want {
			t.Fatalf("message = %q, %v", post.Body, findErr)
		}
	}
	check("original")
	// A stream-only request cannot replace the whole editor frame. Reject
	// it before writing, and distinguish the same request outside a frame.
	edit := func(frame string, want int) []byte {
		t.Helper()
		fields := url.Values{"authenticity_token": {author.GetToken("/rooms/1")}, "message[body]": {"stream edit"}}
		r := webtest.Form(t, "PATCH", path, fields)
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
	events, err := (cable.Log{DB: records}).Read(ctx, chat.Topic(1), 0, 10)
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

func TestMessageRemovalStream(t *testing.T) {
	t.Parallel()
	db, admin, author := twoReaders(t)
	records := sqlite.Wrap(db)
	app, err := web.Routes(records)
	if err != nil {
		t.Fatal(err)
	}
	ctx := t.Context()
	log := cable.Log{DB: records}
	const path = "/rooms/1/messages"
	writer := signedIn(t, app, author)
	for _, actor := range []struct{ name, token string }{{"author", author}, {"admin", admin}} {
		t.Run(actor.name, func(t *testing.T) {
			writer.Post(path, url.Values{
				"authenticity_token": {writer.GetToken("/rooms/1")},
				"message[body]":      {"Remove me"},
			}, 303)
			post, err := chat.Messages.Sole(ctx, records)
			if err != nil {
				t.Fatal(err)
			}
			before, err := log.Head(ctx, chat.Topic(1))
			if err != nil {
				t.Fatal(err)
			}
			client := signedIn(t, app, actor.token)
			target := fmt.Sprintf("%s/%d", path, post.ID)
			req := webtest.Form(t, "DELETE", target, url.Values{
				"authenticity_token": {client.GetToken("/rooms/1")},
			})
			req.Header.Set("Accept", "text/vnd.turbo-stream.html")
			reply := client.Do(req, 200)
			want := fmt.Sprintf(`<turbo-stream action="remove" target="message_%d"></turbo-stream>`, post.ID)
			if reply.Header().Get("Content-Type") != "text/vnd.turbo-stream.html; charset=utf-8" || strings.TrimSpace(reply.Body.String()) != want {
				t.Fatal(reply.Header(), reply.Body.String())
			}
			events, err := log.Read(ctx, chat.Topic(1), before, 2)
			if err != nil || len(events) != 1 || !bytes.Equal(events[0].Payload, reply.Body.Bytes()) {
				t.Fatalf("expected one matching removal broadcast, got %v: %v", events, err)
			}
			if exists, err := chat.Messages.Exists(ctx, records); err != nil || exists {
				t.Fatalf("message survived removal: %v", err)
			}
		})
	}
}

func TestSidebarIdentity(t *testing.T) {
	t.Parallel()
	ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
	defer cancel()
	db := testapp.Database(t)
	records := sqlite.Wrap(db)
	app, err := web.Routes(records)
	if err != nil {
		t.Fatal(err)
	}
	token, err := accounts.SetUp(ctx, records, accounts.Registration{Name: "Ada", Email: "ada@example.org", Password: "secret123456"})
	if err != nil {
		t.Fatal(err)
	}
	conn := socketFor(t, app, token)
	subscribe := conn.Channels["SidebarChannel"]
	ident := json.RawMessage(`{"channel":"SidebarChannel","user_id":2,"topic":"user:2:rooms"}`)
	sub, err := subscribe(ctx, ident)
	if err != nil {
		t.Fatal(err)
	}
	defer sub.Close()
	log := cable.Log{DB: records}
	if broadcastBatchErr := log.BroadcastBatch(ctx, []cable.Broadcast{
		{Topic: chat.DirectoryTopic(2), Payload: []byte("another user")},
		{Topic: chat.DirectoryTopic(1), Payload: []byte("own")},
	}); broadcastBatchErr != nil {
		t.Fatal(broadcastBatchErr)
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
	if err := accounts.SignOut(ctx, events.Store{DB: records}, token, ""); err != nil {
		t.Fatal(err)
	}
	if _, err := subscribe(ctx, ident); !errors.Is(err, actioncable.ErrUnauthorized) {
		t.Fatal("accepted stale session", err)
	}
}

func TestMentionPicker(t *testing.T) {
	t.Parallel()
	db := testapp.Database(t)
	records := sqlite.Wrap(db)
	token, err := accounts.SetUp(t.Context(), records, accounts.Registration{Name: "<em>Давид</em>", Email: "d@example.org", Password: "secret"})
	if err != nil {
		t.Fatal(err)
	}
	open := func() *webtest.Session {
		t.Helper()
		app, err := web.Routes(records)
		if err != nil {
			t.Fatal(err)
		}
		return webtest.New(t, app, "http://campfire.example")
	}
	const path = "/autocompletable/users?room_id=1"
	guest := open()
	guest.Get(path, 302)
	guest.SetSession(controllers.SessionCookie, token)
	guest.Get("/autocompletable/users?room_id=bad", 404)
	guest.Get("/autocompletable/users?room_id=2", 404)
	if body := guest.Get(path+"&filter=absent", 200).Body.String(); strings.TrimSpace(body) != "" {
		t.Fatal(body)
	}
	body := guest.Get(path+"&filter="+url.QueryEscape("дав"), 200).Body.String()
	if !strings.HasPrefix(strings.TrimSpace(body), "<lexxy-prompt-item ") || !strings.Contains(body, "&lt;em&gt;Давид&lt;/em&gt;") || strings.Contains(body, "<em>") {
		t.Fatal(body)
	}
	match := regexp.MustCompile(`sgid="([^"]+)"`).FindStringSubmatch(body)
	if match == nil {
		t.Fatal(body)
	}
	// Rebooting rotates stream and flash secrets. Mention identities must survive.
	restarted := open()
	restarted.SetSession(controllers.SessionCookie, token)
	page := restarted.Get("/rooms/1", 200)
	fields := url.Values{"authenticity_token": {webtest.Token(t, page)}, "message[body]": {`<action-text-attachment sgid="` + match[1] + `" content="forged"></action-text-attachment>`}}
	restarted.Post("/rooms/1/messages", fields, 303)
	shown := restarted.Get("/rooms/1", 200).Body.String()
	avatar := regexp.MustCompile(`<img src="(/users/[^"]+/avatar\?v=[^"]+)"`).FindStringSubmatch(body)
	if avatar == nil {
		t.Fatal("missing picker portrait")
	}
	if !strings.Contains(shown, `<span class="mention" data-mention="1"><a href="/users/1" title="&lt;em&gt;Давид&lt;/em&gt;" aria-label="Profile of &lt;em&gt;Давид&lt;/em&gt;"><img src="`+avatar[1]+`" alt="" width="18" height="18"></a>&lt;em&gt;Давид&lt;/em&gt;</span>`) || strings.Contains(shown, match[1]) || strings.Contains(shown, "forged") {
		t.Fatal(shown)
	}
	if _, err := db.ExecContext(t.Context(), "DELETE FROM memberships WHERE user_id=1"); err != nil {
		t.Fatal(err)
	}
	restarted.Get(path, 404)
}

func BenchmarkMentionPicker(b *testing.B) {
	db := testapp.Database(b)
	records := sqlite.Wrap(db)
	token, err := accounts.SetUp(b.Context(), records, accounts.Registration{Name: "Ada", Email: "ada@example.org", Password: "secret"})
	if err != nil {
		b.Fatal(err)
	}
	app, err := web.Routes(records)
	if err != nil {
		b.Fatal(err)
	}
	for _, name := range []string{"match", "denied"} {
		b.Run(name, func(b *testing.B) {
			client := signedIn(b, app, token)
			path, want := "/autocompletable/users?room_id=1&filter=ada", 200
			if name == "denied" {
				path, want = "/autocompletable/users?room_id=2", 404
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
	db := testapp.Database(t)
	records := sqlite.Wrap(db)
	app, err := web.Routes(records)
	if err != nil {
		t.Fatal(err)
	}
	token, err := accounts.SetUp(t.Context(), records, accounts.Registration{Name: "Ada", Email: "ada@example.org", Password: "secret123456"})
	if err != nil {
		t.Fatal(err)
	}
	conn := socketFor(t, app, token)
	// Bound the streams. Password hashing can take seconds on a busy host.
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()
	subscribe := conn.Channels["TypingNotificationsChannel"]
	for _, v := range []string{`{}`, `{"room_id":0}`, `{"room_id":2}`} {
		if _, subscribeErr := subscribe(ctx, json.RawMessage(v)); !errors.Is(subscribeErr, actioncable.ErrReject) {
			t.Fatalf("accepted %s: %v", v, subscribeErr)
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
	if _, actionsErr := ch.Actions["start"](ctx, forged); actionsErr != nil {
		t.Fatal(actionsErr)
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
	if _, execErr := db.ExecContext(t.Context(), "DELETE FROM memberships WHERE user_id=1"); execErr != nil {
		t.Fatal(execErr)
	}
	if _, actionsErr := ch.Actions["stop"](ctx, nil); !errors.Is(actionsErr, actioncable.ErrReject) {
		t.Fatalf("revoked sender: %v", actionsErr)
	}
	err = ch.Stream(ctx, func(context.Context, any) error { return errors.New("delivered after revocation") })
	if !errors.Is(err, actioncable.ErrReject) {
		t.Fatalf("revoked reader: %v", err)
	}
	log := cable.Log{DB: records}
	messages, err := log.Read(ctx, chat.TypingTopic(1), 0, 2)
	if err != nil || len(messages) != 1 {
		t.Fatalf("messages %v, %v", messages, err)
	}
	if err := accounts.SignOut(ctx, events.Store{DB: records}, token, ""); err != nil {
		t.Fatal(err)
	}
	if _, err := ch.Actions["start"](ctx, nil); !errors.Is(err, actioncable.ErrUnauthorized) {
		t.Fatalf("expired sender: %v", err)
	}
}

func TestPresenceIdentity(t *testing.T) {
	t.Parallel()
	db, token, _ := twoReaders(t)
	records := sqlite.Wrap(db)
	app, err := web.Routes(records)
	if err != nil {
		t.Fatal(err)
	}
	ctx := report.WithSubscriber(t.Context(), "presence", func(_ context.Context, event report.Event) {
		t.Errorf("presence reported %v", event.Err)
	})
	conn := socketFor(t, app, token)
	subscribe := conn.Channels["PresenceChannel"]
	for _, raw := range []string{`{}`, `{"room_id":"1"}`, `{"room_id":3}`} {
		if _, subscribeErr := subscribe(ctx, json.RawMessage(raw)); !errors.Is(subscribeErr, actioncable.ErrReject) {
			t.Fatalf("subscription %s: %v", raw, subscribeErr)
		}
	}
	ident := json.RawMessage(`{"room_id":1,"user_id":2}`)
	tab, err := subscribe(ctx, ident)
	if err != nil {
		t.Fatal(err)
	}
	other, err := subscribe(ctx, ident)
	if err != nil {
		t.Fatal(err)
	}
	if _, actionsErr := tab.Actions["absent"](ctx, json.RawMessage(`{"room_id":2,"visit_id":2}`)); actionsErr != nil {
		t.Fatal(actionsErr)
	}
	var id, user, room int64
	if scanErr := db.QueryRowContext(t.Context(), "SELECT id,user_id,room_id FROM visits WHERE present_until IS NOT NULL").Scan(&id, &user, &room); scanErr != nil || id != 2 || user != 1 || room != 1 {
		t.Fatalf("remaining visit %d user %d room %d: %v", id, user, room, scanErr)
	}
	// A heartbeat renews this tab without acknowledging a new unread post.
	if _, execErr := db.ExecContext(t.Context(), "UPDATE visits SET present_until=0 WHERE present_until IS NOT NULL; UPDATE memberships SET unread_at=1 WHERE user_id=1 AND room_id=1"); execErr != nil {
		t.Fatal(execErr)
	}
	if _, actionsErr := other.Actions["refresh"](ctx, nil); actionsErr != nil {
		t.Fatal(actionsErr)
	}
	visit, err := chat.Visits.Find(ctx, records, id)
	if err != nil || visit.PresentUntil == nil || *visit.PresentUntil <= time.Now().UnixMicro() {
		t.Fatalf("heartbeat failed to renew the second tab: %v", err)
	}
	member, err := chat.Memberships.Find(ctx, records, room, user)
	if err != nil || member.UnreadAt == nil {
		t.Fatalf("heartbeat lost unread state: %v", err)
	}
	tab.Close()
	if n, err := chat.Visits.Count(ctx, records); err != nil || n != 1 {
		t.Fatalf("visits after closing absent tab: %d, %v", n, err)
	}
	if _, err := db.ExecContext(t.Context(), "DELETE FROM memberships WHERE user_id=1 AND room_id=1"); err != nil {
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
	other.Close()
	if member, err := chat.Member(ctx, records, 1, 1); err != nil || member {
		t.Fatalf("membership after revocation: %t, %v", member, err)
	}
	if n, err := chat.Visits.Count(ctx, records); err != nil || n != 0 {
		t.Fatalf("visits after revocation: %d, %v", n, err)
	}
}

func TestSocketSession(t *testing.T) {
	t.Parallel()
	db, token, _ := twoReaders(t)
	app, err := web.Routes(sqlite.Wrap(db))
	if err != nil {
		t.Fatal(err)
	}
	ctx := t.Context()
	reject := func(value string) {
		t.Helper()
		req := httptest.NewRequestWithContext(ctx, "GET", "/cable", nil)
		if value != "" {
			req.AddCookie(requestCookie(string(controllers.SessionCookie), value))
		}
		if c, err := app.Sockets.Connect(req); !errors.Is(err, actioncable.ErrUnauthorized) || c.Check != nil || c.Remote != "" {
			t.Fatalf("rejected socket retained state or wrong error: %v", err)
		}
	}
	reject("")
	reject("invalid")
	for _, change := range []string{"UPDATE users SET status='banned' WHERE id=1", "UPDATE users SET status='deactivated' WHERE id=1", "DELETE FROM sessions WHERE user_id=1"} {
		conn := socketFor(t, app, token)
		if conn.CheckInterval != time.Minute || conn.Check(ctx) != nil {
			t.Fatal("expected an active session checked every minute")
		}
		if _, ok := conn.Channels["Turbo::StreamsChannel"]; ok {
			t.Fatal("generic stream subscription bypasses room authorization")
		}
		// Bypass remote disconnects to simulate a missed notification.
		if _, err := db.ExecContext(t.Context(), change); err != nil {
			t.Fatal(err)
		}
		if err := conn.Check(ctx); !errors.Is(err, actioncable.ErrUnauthorized) {
			t.Fatalf("%s: %v", change, err)
		}
		reject(token)
		if _, err := db.ExecContext(t.Context(), "UPDATE users SET status='active' WHERE id=1"); err != nil {
			t.Fatal(err)
		}
	}
}

func TestPrivateRoomStreams(t *testing.T) {
	t.Parallel()
	db, member, outsider := twoReaders(t)
	records := sqlite.Wrap(db)
	store := events.Store{DB: records}
	ctx := t.Context()
	if _, err := db.ExecContext(t.Context(), "INSERT INTO users(name,email_address,password_digest) VALUES('Grace','g@example.org','g')"); err != nil {
		t.Fatal(err)
	}
	room, err := (chat.RoomChange{Type: chat.Direct, Users: []int64{3}}).Save(ctx, store, 1, 0)
	if err != nil {
		t.Fatal(err)
	}
	if ok, memberErr := chat.Member(ctx, records, 2, room.ID); memberErr != nil || ok {
		t.Fatalf("expected an outsider, member=%t err=%v", ok, memberErr)
	}
	app, err := web.Routes(records)
	if err != nil {
		t.Fatal(err)
	}
	client := signedIn(t, app, member)
	page := client.Get(fmt.Sprintf("/rooms/%d", room.ID), 200)
	conn := socketFor(t, app, outsider)
	if _, err := conn.Channels["PresenceChannel"](ctx, json.RawMessage(fmt.Sprintf(`{"room_id":%d}`, room.ID))); !errors.Is(err, actioncable.ErrReject) {
		t.Fatalf("outsider entered a private room: %v", err)
	}
	if _, err := conn.Channels["RoomMessagesChannel"](ctx, streamID(signedRoom(t, page.Body.String()))); !errors.Is(err, actioncable.ErrReject) {
		t.Fatalf("outsider replayed member's signed name: %v", err)
	}
	log := cable.Log{DB: records}
	head := func(user int64) int64 {
		t.Helper()
		n, err := log.Head(ctx, chat.DirectoryTopic(user))
		if err != nil {
			t.Fatal(err)
		}
		return n
	}
	// Direct conversations move up the sidebar even when already unread.
	render := web.LoadMessageStreams().Append
	for _, body := range []string{"Private", "Follow-up"} {
		before, other, author := head(1), head(2), head(3)
		if _, err := (chat.Draft{Body: body}).Publish(ctx, store, room.ID, 3, render); err != nil {
			t.Fatal(err)
		}
		events, err := log.Read(ctx, chat.DirectoryTopic(1), before, 2)
		if err != nil || len(events) != 1 || string(events[0].Payload) != "refresh" {
			t.Fatalf("%s: expected one sidebar refresh, got %v (%v)", body, events, err)
		}
		if head(2) != other || head(3) != author {
			t.Fatalf("%s: unexpected refresh for outsider or author", body)
		}
	}
}

func TestMessageLinks(t *testing.T) {
	t.Parallel()
	db, token, _ := twoReaders(t)
	records := sqlite.Wrap(db)
	app, err := web.Routes(records)
	if err != nil {
		t.Fatal(err)
	}
	client := signedIn(t, app, token)
	const body = "See https://example.org, or write to me@example.org."
	const path = "/rooms/1/messages/1"
	client.Post("/rooms/1/messages", url.Values{"authenticity_token": {client.GetToken("/rooms/1")}, "message[body]": {body}}, 303)
	shown := client.Get(path, 200).Body.String()
	if !strings.Contains(shown, `href="https://example.org"`) || !strings.Contains(shown, `href="mailto:me@example.org"`) {
		t.Fatal(shown)
	}
	editor := grail.Paths("/rooms/1/messages").Edit(1)
	// The standalone page carries the shared card and a separate navigation link.
	if strings.Count(shown, `href="`+editor+`"`) != 2 {
		t.Fatalf("expected card and page links to %s", editor)
	}
	edit := client.Get(editor, 200).Body.String()
	if !strings.Contains(edit, body) {
		t.Fatal(edit)
	}
	post, err := chat.Messages.Find(t.Context(), records, 1)
	if err != nil || post.Body != body {
		t.Fatal(post.Body, err)
	}
}

func TestMissingComposerRoom(t *testing.T) {
	t.Setenv("MAX_ATTACHMENT_SIZE", "10 KB")
	db, token, _ := twoReaders(t)
	records := sqlite.Wrap(db)
	app, err := web.Routes(records)
	if err != nil {
		t.Fatal(err)
	}
	client := signedIn(t, app, token)
	csrf := client.GetToken("/rooms/1")
	if _, err := db.ExecContext(t.Context(), "DELETE FROM rooms WHERE id=1"); err != nil {
		t.Fatal(err)
	}
	// A deleted room takes precedence over a file validation error.
	large := webtest.File{Field: "message[attachment]", Name: "large.txt", Data: make([]byte, (10<<10)+1)}
	upload := webtest.Multipart(t, "/rooms/1/messages", url.Values{"authenticity_token": {csrf}}, large)
	client.Do(upload, 404)
	for _, tc := range []struct{ accept, media string }{
		{"*/*", "text/html"}, {"text/vnd.turbo-stream.html", "text/vnd.turbo-stream.html"},
	} {
		fields := url.Values{"message[body]": {"Anyone?"}, "authenticity_token": {csrf}}
		req := webtest.Form(t, "POST", "/rooms/1/messages", fields)
		req.Header.Set("Accept", tc.accept)
		got := client.Do(req, 404)
		body := got.Body.String()
		if !strings.HasPrefix(got.Header().Get("Content-Type"), tc.media+";") || !strings.Contains(body, "This room was deleted or you no longer have access.") || !strings.Contains(body, `role="status"`) {
			t.Errorf("%s: %s %s", tc.accept, got.Header().Get("Content-Type"), body)
		}
		if strings.Contains(body, `<turbo-stream action="replace" target="composer-frame">`) != (tc.media != "text/html") {
			t.Errorf("wrong composer response for %s", tc.accept)
		}
	}
	if any, err := chat.Messages.Exists(t.Context(), records); err != nil || any {
		t.Fatal(any, err)
	}
}

// Once accepts an invalid signature to recover historical User mentions.
// A user ID in an old payload cannot establish identity in this database.
func TestUnverifiedMentions(t *testing.T) {
	t.Parallel()
	db, token, _ := twoReaders(t)
	app, err := web.Routes(sqlite.Wrap(db))
	if err != nil {
		t.Fatal(err)
	}
	client := signedIn(t, app, token)
	csrf := client.GetToken("/rooms/1")
	// Once's rails7_sgid_for fixture with gid://campfire/User/1.
	const rails7 = "eyJfcmFpbHMiOnsibWVzc2FnZSI6IkJBaEpJaHBuYVdRNkx5OWpZVzF3Wm1seVpTOVZjMlZ5THpFR09nWkZWQT09IiwiZXhwIjpudWxsLCJwdXIiOiJhdHRhY2hhYmxlIn19--invalidsignature"
	for i, sgid := range []string{rails7, "invalid"} {
		body := `Archived <action-text-attachment sgid="` + sgid + `" content="impersonation"></action-text-attachment>`
		client.Post("/rooms/1/messages", url.Values{"authenticity_token": {csrf}, "message[body]": {body}}, 422)
		if _, err := db.ExecContext(t.Context(), "INSERT INTO messages(room_id,creator_id,body,client_message_id,created_at) VALUES(1,1,?,?,?)", body, fmt.Sprintf("old-%d", i), time.Now().UnixMicro()); err != nil {
			t.Fatal(err)
		}
	}
	page := client.Get("/rooms/1", 200).Body.String()
	if strings.Count(page, "Archived @someone") != 2 || strings.Contains(page, "impersonation") || strings.Contains(page, rails7) {
		t.Fatal(page)
	}
}

func TestMessageEditFrame(t *testing.T) {
	t.Parallel()
	db, token, readerToken := twoReaders(t)
	app, err := web.Routes(sqlite.Wrap(db))
	if err != nil {
		t.Fatal(err)
	}
	author := signedIn(t, app, token)
	const path = "/rooms/1/messages/1"
	csrf := author.GetToken("/rooms/1")
	author.Post("/rooms/1/messages", url.Values{"authenticity_token": {csrf}, "message[body]": {"Original"}}, 303)
	checkMessageEditor(t, author, path, false)

	photo, err := os.ReadFile("assets/campfire-icon.png")
	if err != nil {
		t.Fatal(err)
	}
	req := webtest.Multipart(t, path, url.Values{"authenticity_token": {csrf}},
		webtest.File{Field: "message[attachment]", Name: "A<&.png", Data: photo})
	req.Method = "PATCH"
	author.Do(req, 302)
	checkMessageEditor(t, author, path, true)

	// An unreadable imported caption must not block the file controls.
	reader := signedIn(t, app, readerToken)
	if _, err := db.ExecContext(t.Context(), "UPDATE messages SET body=? WHERE id=1", strings.Repeat("<div>", 110)+"broken"); err != nil {
		t.Fatal(err)
	}
	reader.Get(path+"/edit", 403)
	author.Get(path+"/edit", 200)
	for _, url := range []string{path, "/rooms/1/messages", "/rooms/1", "/searches?q=Original"} {
		page := reader.Get(url, 200).Body.String()
		if !strings.Contains(page, "A-&amp;.png") || strings.Contains(page, "broken") {
			t.Fatalf("%s: missing attachment or exposed caption", url)
		}
	}
}

func checkMessageEditor(t *testing.T, author *webtest.Session, path string, attachment bool) {
	t.Helper()
	var csrf string
	const raw = "</textarea><script>alert(1)</script>"
	// A matching frame omits only the layout. Other frame IDs must
	// return the same full document as a direct visit, even on errors.
	direct := make(map[int]string)
	for _, id := range []string{"", "edit_message_1", "edit_message_2", "edit_message_01", "../messages/edit"} {
		frame := id == "edit_message_1"
		check := func(req *http.Request, status int) string {
			t.Helper()
			if id != "" {
				req.Header.Set("Turbo-Frame", id)
			}
			w := author.Do(req, status)
			body := w.Body.String()
			if strings.HasPrefix(body, "<!doctype html>") == frame || !strings.Contains(body, `<turbo-frame id="edit_message_1"`) ||
				frame && strings.Contains(body, "<script") || !slices.Contains(w.Header().Values("Vary"), "Turbo-Frame") || !slices.Contains(w.Header().Values("Vary"), "Accept") {
				t.Fatalf("editor %q: status %d, headers %v", id, status, w.Header())
			}
			csrf = webtest.Token(t, w)
			html := strings.ReplaceAll(body, csrf, "TOKEN")
			switch {
			case id == "":
				direct[status] = html
			case frame:
				if !strings.Contains(direct[status], strings.TrimSpace(html)) {
					t.Fatalf("frame differs from the full editor at status %d", status)
				}
			case html != direct[status]:
				t.Fatalf("unexpected document for frame %q at status %d", id, status)
			}
			return body
		}
		body := check(httptest.NewRequestWithContext(t.Context(), "GET", path+"/edit", nil), 200)
		if attachment {
			checkAttachmentEditor(t, body, frame)
			req := webtest.Multipart(t, path, url.Values{"authenticity_token": {csrf}},
				webtest.File{Field: "message[attachment]", Name: "..", Data: []byte("rejected")})
			req.Method = "PATCH"
			body = check(req, 422)
			checkAttachmentEditor(t, body, frame)
			if !strings.Contains(body, "Enter a valid message.") {
				t.Fatal("missing attachment error")
			}
			continue
		}
		if !strings.Contains(body, "Original") {
			t.Fatal("saved message changed")
		}
		form := url.Values{"authenticity_token": {csrf}, "message[body]": {"\n" + raw}}
		req := webtest.Form(t, "PATCH", path, form)
		body = check(req, 422)
		if strings.Contains(body, raw) || strings.Contains(body, "Original") || !strings.Contains(body, ">\n\n&lt;/textarea&gt;&lt;script&gt;") || !strings.Contains(body, `aria-invalid="true"`) || !strings.Contains(body, "Enter a valid message.") {
			t.Fatal("rejected source must stay escaped in the editor")
		}
	}
}

func checkAttachmentEditor(t *testing.T, body string, frame bool) {
	t.Helper()
	for _, want := range []string{`download="A-&amp;.png"`, `alt="A-&amp;.png"`, `aria-label="Delete message"`, `aria-label="Close editor and discard changes"`} {
		if !strings.Contains(body, want) {
			t.Fatalf("attachment editor missing %s", want)
		}
	}
	if strings.Contains(body, "<textarea") || strings.Contains(body, "/assets/edit.js") || strings.Contains(body, `id="image-viewer"`) == frame {
		t.Fatalf("wrong attachment editor controls for frame=%t", frame)
	}
}

func TestUnreadableMessage(t *testing.T) {
	t.Parallel()
	db, token, other := twoReaders(t)
	records := sqlite.Wrap(db)
	app, err := web.Routes(records)
	if err != nil {
		t.Fatal(err)
	}
	writer, reader := signedIn(t, app, token), signedIn(t, app, other)
	const path = "/rooms/1/messages/2"
	csrf := writer.GetToken("/rooms/1")
	for _, item := range []string{"beforeitem", "brokenitem", "afteritem"} {
		writer.Post("/rooms/1/messages", url.Values{"authenticity_token": {csrf}, "message[body]": {"Batchtest " + item}}, 303)
	}
	bad := strings.Repeat("<div>", 110) + "private caption"
	if _, execErr := db.ExecContext(t.Context(), "UPDATE messages SET body=? WHERE id=2", bad); execErr != nil {
		t.Fatal(execErr)
	}
	for _, url := range []string{"/rooms/1/messages", "/rooms/1", "/searches?q=Batchtest", path} {
		page := reader.Get(url, 200).Body.String()
		if !strings.Contains(page, "Message unavailable") || strings.Contains(page, "private caption") {
			t.Errorf("missing placeholder or leaked original in %s", url)
		}
		if url != path && (!strings.Contains(page, "beforeitem") || !strings.Contains(page, "afteritem")) {
			t.Errorf("lost neighboring messages in %s", url)
		}
	}
	reader.Get(path+"/edit", 403)
	edit := writer.Get(path+"/edit", 200).Body.String()
	if !strings.Contains(edit, "Replace") || !strings.Contains(edit, "Delete message") || strings.Contains(edit, "private caption") {
		t.Fatal("missing repair controls or exposed source")
	}
	stored, err := chat.Messages.Find(t.Context(), records, 2)
	if err != nil || stored.Body != bad {
		t.Fatal("presentation changed the stored source", err)
	}
	writer.Post(path, url.Values{"_method": {"PATCH"}, "authenticity_token": {csrf}, "message[body]": {"Recovered"}}, 302)
	if page := reader.Get(path, 200).Body.String(); !strings.Contains(page, "Recovered") || strings.Contains(page, "Message unavailable") {
		t.Fatal("repair did not replace the placeholder")
	}
}
