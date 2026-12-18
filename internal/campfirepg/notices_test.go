package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"
	"time"

	"github.com/coder/websocket"
	"github.com/coder/websocket/wsjson"
	"github.com/mbriggs/grail/cable"
	"github.com/mbriggs/grail/internal/campfirepg/chat"
	"github.com/mbriggs/grail/internal/campfirepg/web"
	"github.com/mbriggs/grail/job"
	"github.com/mbriggs/grail/record"
)

type roomSocket struct {
	t   *testing.T
	ctx context.Context
	ws  *websocket.Conn
}

type roomFrame struct {
	Type, Identifier string
	Message          json.RawMessage
}

func (s roomSocket) next() roomFrame {
	s.t.Helper()
	for {
		var frame roomFrame
		check(s.t, wsjson.Read(s.ctx, s.ws, &frame))
		if frame.Type != "ping" {
			return frame
		}
	}
}
func (s roomSocket) expect(kind, id string) json.RawMessage {
	s.t.Helper()
	frame := s.next()
	if frame.Type != kind || frame.Identifier != id {
		s.t.Fatalf("want %s %s, got %+v", kind, id, frame)
	}
	return frame.Message
}
func (s roomSocket) subscribe(id, want string) {
	s.t.Helper()
	check(s.t, wsjson.Write(s.ctx, s.ws, map[string]string{"command": "subscribe", "identifier": id}))
	s.expect(want, id)
}

func TestStreamRotation(t *testing.T) {
	t.Parallel()
	for _, pair := range [][2]string{{"", testPreviousStreamKey}, {testStreamKey, testStreamKey}, {testStreamKey, "short"}, {"short", ""}} {
		if _, err := streamVerifier(pair[0], pair[1]); err == nil {
			t.Fatal("invalid key configuration")
		}
	}
	// Active Support JSON and SHA256 fixtures for the rooms sidebar.
	const old = "InJvb21zIg==--9e6608d47aa020cc99c7e37fdc6fc28a4542c921ec25e4c872c1d1a2327c8234"
	const unconfigured = "InJvb21zIg==--4bc5433b2599e2b75ac6f7ea5829d2e1a0ff8bc9"
	both, err := streamVerifier(testStreamKey, testPreviousStreamKey)
	check(t, err)
	current, err := streamVerifier(testStreamKey, "")
	check(t, err)
	if _, err := current.Verify(old); err == nil {
		t.Fatal("retired key accepted")
	}
	next, err := both.Sign("rooms", time.Time{})
	check(t, err)
	if value, err := current.Verify(next); err != nil || value != "rooms" {
		t.Fatal(value, err)
	}
	db := database(t)
	browser, _ := installed(t, db)
	ctx, cancel := context.WithTimeout(t.Context(), 8*time.Second)
	defer cancel()
	dial := socketServer(t, db)
	for _, token := range []string{unconfigured, old, next} {
		s := roomSocket{t, ctx, dial(browser)}
		s.expect("welcome", "")
		id := fmt.Sprintf(`{"channel":"Turbo::StreamsChannel","signed_stream_name":%q}`, token)
		if token == unconfigured {
			s.subscribe(id, "reject_subscription")
		} else {
			s.subscribe(id, "confirm_subscription")
		}
	}
}

func TestSignedRoomStreams(t *testing.T) {
	t.Parallel()
	db := database(t)
	browser, _ := installed(t, db)
	ctx, cancel := context.WithTimeout(t.Context(), 8*time.Second)
	defer cancel()
	dial := socketServer(t, db)
	s := roomSocket{t, ctx, dial(browser)}
	s.expect("welcome", "")
	// Turbo's JSON/SHA256 verifier with the fixture key from liveServer.
	const valid = "IloybGtPaTh2WTJGdGNHWnBjbVV2VW05dmJTOHg6bWVzc2FnZXMi--3bd488f16d6db42d153d84f483d45edda02e767feacf49fcdfc30fd88a52ff71"
	const rooms = "InJvb21zIg==--178f69c7261e2762db99546300583d93b518e6ae8808bd64cff4d2ff5866c2b4"
	id := func(channel, name string) string {
		data, err := json.Marshal(map[string]any{"channel": channel, "signed_stream_name": name, "room_id": 999})
		check(t, err)
		return string(data)
	}
	for _, bad := range []string{"", "Z2lkOi8vY2FtcGZpcmUvUm9vbS8x:messages", valid + "x", rooms} {
		s.subscribe(id("RoomMessagesChannel", bad), "reject_subscription")
	}
	s.subscribe(id("Turbo::StreamsChannel", valid), "reject_subscription")
	s.subscribe(id("Turbo::StreamsChannel", rooms), "confirm_subscription")
	room := id("RoomMessagesChannel", valid)
	// The signed room wins over the invalid room_id.
	s.subscribe(room, "confirm_subscription")
	var refresh string
	check(t, json.Unmarshal(s.expect("", room), &refresh))
	if refresh != `<turbo-stream action="refresh"></turbo-stream>` {
		t.Fatal(refresh)
	}
	// Use a separate socket so the sidebar cannot race the revocation assertion.
	watcher := roomSocket{t, ctx, dial(browser)}
	watcher.expect("welcome", "")
	watcher.subscribe(room, "confirm_subscription")
	watcher.expect("", room)
	_, err := db.Exec(ctx, "DELETE FROM memberships WHERE room_id=1")
	check(t, err)
	watcher.expect("reject_subscription", room)
	watcher.subscribe(room, "reject_subscription")
}

func TestUnreadChannel(t *testing.T) {
	t.Parallel()
	db := database(t)
	ada, join := installed(t, db)
	bea := newBrowser(web.Routes(db))
	expect(t, bea.request(join, nil, nil), 200, "")
	data := signup()
	data.Set("user[name]", "Bea")
	data.Set("user[email_address]", "bea@example.org")
	expect(t, bea.request(join, data, nil), 302, "/")
	expect(t, ada.request("/rooms/closeds", url.Values{"room[name]": {"Secret"}, "user_ids[]": {"1"}}, nil), 302, "/rooms/2")
	ctx, cancel := context.WithTimeout(t.Context(), 8*time.Second)
	defer cancel()
	s := roomSocket{t, ctx, socketServer(t, db)(bea)}
	s.expect("welcome", "")
	const sub = `{"channel":"UnreadRoomsChannel","user_id":1}`
	s.subscribe(sub, "confirm_subscription")
	worker, err := buildWorker(db, web.Config{}, []string{"campfire.broadcast_unread"})
	check(t, err)
	log := cable.Postgres{DB: db}
	head := func(user, want int64) {
		t.Helper()
		pos, err := log.Head(ctx, chat.UnreadTopic(user))
		check(t, err)
		if pos != want {
			t.Fatalf("user %d has %d notifications, want %d", user, pos, want)
		}
	}
	post := func(room int64) chat.Message {
		t.Helper()
		msg, err := (chat.User{ID: 1}).Post(ctx, db, room, chat.Post{Body: "news"})
		check(t, err)
		return msg
	}
	// A connected sender receives private activity. The forged selector on
	// Bea's subscription must never route this notification to her.
	session, err := chat.Sessions.Where(chat.Sessions.UserID.Eq(1)).First(ctx, db)
	check(t, err)
	visit, err := session.Visit(ctx, db, 2)
	check(t, err)
	check(t, visit.Present(ctx, db))
	// Bea satisfies the connected arm of the OR, but only in room 1.
	beaSession, err := chat.Sessions.Where(chat.Sessions.UserID.Eq(2)).First(ctx, db)
	check(t, err)
	other, err := beaSession.Visit(ctx, db, 1)
	check(t, err)
	check(t, other.Present(ctx, db))
	post(2)
	check(t, worker.Drain(ctx))
	head(1, 1)
	head(2, 0)
	check(t, other.Leave(ctx, db))
	first := post(1)
	check(t, (chat.User{ID: 2}).Read(ctx, db, 1, first.ID))
	check(t, worker.Drain(ctx))
	head(2, 0)
	next := post(1)
	head(2, 0)
	check(t, worker.Drain(ctx))
	head(2, 1)
	var payload map[string]float64
	check(t, json.Unmarshal(s.expect("", sub), &payload))
	if len(payload) != 2 || payload["roomId"] != 1 || payload["at"] != float64(next.CreatedAt.UnixMicro())/1e6 {
		t.Fatal(payload)
	}
	entries, err := log.Read(ctx, chat.UnreadTopic(2), 0, 1)
	check(t, err)
	var notice chat.RoomNotice
	check(t, json.Unmarshal(entries[0].Payload, &notice))
	post(1)
	_, err = db.Exec(ctx, "DELETE FROM memberships WHERE user_id=2")
	check(t, err)
	_, err = chat.Memberships.Create(ctx, db, chat.Memberships.RoomID.Set(1), chat.Memberships.UserID.Set(2), chat.Memberships.UnreadAt.Set(time.Now()))
	check(t, err)
	check(t, worker.Drain(ctx))
	head(2, 1)
	ok, _, err := notice.Delivery(ctx, db, beaSession, true, nil)
	check(t, err)
	if ok {
		t.Fatal("old notice crossed membership lifetimes")
	}
}

func TestUnreadPagesAndRollback(t *testing.T) {
	t.Parallel()
	db := database(t)
	installed(t, db)
	ctx := t.Context()
	_, err := db.Exec(ctx, `WITH added AS (
 INSERT INTO users(name,email_address,password_digest)
 SELECT 'member',i||'@example.org','unused' FROM generate_series(1,260) i RETURNING id)
 INSERT INTO memberships(room_id,user_id) SELECT 1,id FROM added`)
	check(t, err)
	worker, err := buildWorker(db, web.Config{}, []string{"campfire.broadcast_unread"})
	check(t, err)
	u := chat.User{ID: 1}
	_, err = u.Post(ctx, db, 1, chat.Post{Body: "archive", Imported: true})
	check(t, err)
	tx, err := db.Begin(ctx)
	check(t, err)
	defer tx.Rollback(context.Background())
	_, err = u.Post(ctx, tx, 1, chat.Post{Body: "rollback"})
	check(t, err)
	check(t, tx.Rollback(ctx))
	var n int
	check(t, db.QueryRow(ctx, "SELECT count(*) FROM grail_jobs.pending WHERE queue='campfire.broadcast_unread'").Scan(&n))
	if n != 0 {
		t.Fatal(n)
	}
	msg, err := u.Post(ctx, db, 1, chat.Post{Body: "deleted"})
	check(t, err)
	check(t, u.DeleteMessage(ctx, db, 1, msg.ID))
	var discarded bool
	check(t, worker.Drain(job.WithObserver(ctx, func(_ context.Context, e job.Event) {
		if e.Kind == job.Discarded && errors.Is(e.Cause, job.ErrRecordNotFound) {
			discarded = true
		}
	})))
	if !discarded {
		t.Fatal("missing message was not discarded")
	}
	msg, err = u.Post(ctx, db, 1, chat.Post{Body: "new"})
	check(t, err)
	poll, err := job.Select(db, nil, chat.UnreadHandler())
	check(t, err)
	// A failed checkpoint must also undo the first page of broadcasts.
	_, err = db.Exec(ctx, `ALTER TABLE grail_jobs.pending ADD CONSTRAINT reject_cursor CHECK (continuation='{}')`)
	check(t, err)
	var interrupted, failed bool
	observed := job.WithObserver(ctx, func(_ context.Context, e job.Event) {
		switch e.Kind {
		case job.ContinuationInterrupted:
			interrupted = e.InTransaction && e.Continuation.Step == "recipients" && e.Continuation.Reason == job.PauseRequested
		case job.Interrupted:
			failed = e.Err != nil
		case job.ResumeScheduled:
			t.Error("reported durable pause after rollback")
		}
	})
	if _, err := poll(observed); err == nil || !interrupted || !failed {
		t.Fatal("expected checkpoint request followed by storage failure", err, interrupted, failed)
	}
	check(t, db.QueryRow(ctx, "SELECT count(*) FROM grail_cable.messages WHERE topic LIKE '%:unreads'").Scan(&n))
	if n != 0 {
		t.Fatal("broadcasts survived rollback", n)
	}
	_, err = db.Exec(ctx, `ALTER TABLE grail_jobs.pending DROP CONSTRAINT reject_cursor`)
	check(t, err)
	var paused int64
	worked, err := poll(job.WithObserver(ctx, func(_ context.Context, e job.Event) {
		if e.Kind == job.ResumeScheduled {
			paused = e.JobID
		}
	}))
	if !worked || err != nil || paused == 0 {
		t.Fatal(worked, err, paused)
	}
	var keyOnly bool
	check(t, db.QueryRow(ctx, `SELECT id=$2 AND payload=jsonb_build_object('MessageID',$1::bigint)
 AND continuation->>'current'='recipients' AND (continuation->>'cursor')::bigint>0
 FROM grail_jobs.pending WHERE queue='campfire.broadcast_unread'`, msg.ID, paused).Scan(&keyOnly))
	if !keyOnly {
		t.Fatal("expected the same job with a separate membership cursor")
	}
	var resumed bool
	check(t, worker.Drain(job.WithObserver(ctx, func(_ context.Context, e job.Event) {
		if e.Kind == job.StepStarted {
			resumed = e.InTransaction && e.JobID == paused && e.Resumptions == 1 && e.Continuation.Step == "recipients" && e.Continuation.Resumed
		}
	})))
	if !resumed {
		t.Fatal("worker did not report resuming the membership scan")
	}
	var distinct int
	check(t, db.QueryRow(ctx, "SELECT count(*),count(distinct topic) FROM grail_cable.messages WHERE topic LIKE '%:unreads'").Scan(&n, &distinct))
	if n != 260 || distinct != 260 {
		t.Fatal(n, distinct)
	}
}

func TestMessageStreamChanges(t *testing.T) {
	t.Parallel()
	db := database(t)
	ada, join := installed(t, db)
	bea := newBrowser(web.Routes(db))
	expect(t, bea.request(join, nil, nil), 200, "")
	registration := signup()
	registration.Set("user[name]", "Bea")
	registration.Set("user[email_address]", "bea@example.org")
	expect(t, bea.request(join, registration, nil), 302, "/")
	ctx, cancel := context.WithTimeout(t.Context(), 8*time.Second)
	defer cancel()
	dial := socketServer(t, db)
	const stream = `{"channel":"RoomMessagesChannel","signed_stream_name":"IloybGtPaTh2WTJGdGNHWnBjbVV2VW05dmJTOHg6bWVzc2FnZXMi--3bd488f16d6db42d153d84f483d45edda02e767feacf49fcdfc30fd88a52ff71"}`
	sockets := []roomSocket{{t, ctx, dial(ada)}, {t, ctx, dial(bea)}}
	for _, s := range sockets {
		s.expect("welcome", "")
		s.subscribe(stream, "confirm_subscription")
		s.expect("", stream)
	}
	expectChange := func(action, target, text string) {
		t.Helper()
		var first string
		for _, s := range sockets {
			var html string
			check(t, json.Unmarshal(s.expect("", stream), &html))
			if !strings.HasPrefix(html, `<turbo-stream action="`+action+`" target="`+target+`">`) || !strings.Contains(html, text) {
				t.Fatalf("%q", html)
			}
			if strings.Contains(html, "authenticity_token") || strings.Contains(html, "/edit") || strings.Contains(html, "<script>") || first != "" && html != first {
				t.Fatalf("unsafe or viewer-specific fragment %q", html)
			}
			first = html
		}
	}
	tx, err := db.Begin(ctx)
	check(t, err)
	defer tx.Rollback(ctx)
	_, err = tx.Exec(ctx, "INSERT INTO messages(room_id,creator_id,body) VALUES (1,1,'rolled back')")
	check(t, err)
	check(t, tx.Rollback(ctx))
	u := chat.User{ID: 1}
	msg, err := u.Post(ctx, db, 1, chat.Post{Body: "<script>unsafe</script>"})
	check(t, err)
	target := fmt.Sprintf("message-%d", msg.ID)
	expectChange("append", "timeline", "&lt;script&gt;unsafe&lt;/script&gt;")
	path := fmt.Sprintf("/rooms/1/messages/%d", msg.ID)
	expect(t, ada.request(path+"/edit", nil, nil), 200, "")
	expect(t, ada.request(path, url.Values{"_method": {"PATCH"}, "message[body]": {"tea & coffee"}}, nil), 302, path)
	expectChange("replace", target, "tea &amp; coffee")
	// Database-side changes must also broadcast, in transaction order.
	_, err = db.Exec(ctx, "UPDATE messages SET body='from SQL' WHERE id=$1", msg.ID)
	check(t, err)
	expectChange("replace", target, "from SQL")
	check(t, u.DeleteMessage(ctx, db, 1, msg.ID))
	expectChange("remove", target, "</turbo-stream>")
	log := cable.Postgres{DB: db}
	entries, err := log.Read(ctx, "messages:1", 0, 8)
	check(t, err)
	if len(entries) != 4 {
		t.Fatal(entries)
	}
	for _, entry := range entries {
		var fields map[string]any
		check(t, json.Unmarshal(entry.Payload, &fields))
		if len(fields) != 2 || fields["id"] != float64(msg.ID) || fields["action"] == nil {
			t.Fatal(fields)
		}
	}
}

func TestStreamResponse(t *testing.T) {
	t.Parallel()
	db := database(t)
	ada, _ := installed(t, db)
	ctx, cancel := context.WithTimeout(t.Context(), 8*time.Second)
	defer cancel()
	socket := roomSocket{t, ctx, socketServer(t, db)(ada)}
	socket.expect("welcome", "")
	const id = `{"channel":"RoomMessagesChannel","signed_stream_name":"IloybGtPaTh2WTJGdGNHWnBjbVV2VW05dmJTOHg6bWVzc2FnZXMi--3bd488f16d6db42d153d84f483d45edda02e767feacf49fcdfc30fd88a52ff71"}`
	socket.subscribe(id, "confirm_subscription")
	socket.expect("", id)
	handler := ada.handler
	accept := "text/vnd.turbo-stream.html;q=0.9"
	ada.handler = http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		r.Header.Set("Accept", "text/html;q=0.3")
		r.Header.Add("Accept", accept)
		handler.ServeHTTP(w, r)
	})
	compare := func(w *httptest.ResponseRecorder) {
		t.Helper()
		expect(t, w, 200, "")
		var html string
		check(t, json.Unmarshal(socket.expect("", id), &html))
		if w.Header().Get("Vary") != "Accept" || w.Header().Get("Content-Type") != "text/vnd.turbo-stream.html; charset=utf-8" || w.Body.String() != html {
			t.Fatalf("POST %s, broadcast %s", w.Body.String(), html)
		}
	}
	compare(ada.request("/rooms/1/messages", url.Values{"message[body]": {"hello"}}, nil))
	compare(ada.request("/rooms/1/messages/1", url.Values{"_method": {"DELETE"}}, nil))
	accept = "text/vnd.turbo-stream.html;q=0, text/html"
	expect(t, ada.request("/rooms/1/messages", url.Values{"message[body]": {"html"}}, nil), 302, "/rooms/1")
}

func TestCampfireStartupRejectsFallbackAlone(t *testing.T) {
	t.Setenv("DATABASE_URL", "postgres://localhost/campfire")
	t.Setenv("CAMPFIRE_ORIGIN", "")
	t.Setenv("CAMPFIRE_STREAM_KEY", "")
	t.Setenv("CAMPFIRE_FALLBACK_STREAM_KEY", "retired")
	if err := run(nil); err == nil || !strings.Contains(err.Error(), "CAMPFIRE_FALLBACK_STREAM_KEY") || strings.Contains(err.Error(), "retired") {
		t.Fatal(err)
	}
}

// No recipient list is frozen in the job. Fail the actual cable append,
// then let an edit or a membership removal win before the retry.
func TestAlertRetry(t *testing.T) {
	t.Parallel()
	ctx, db := t.Context(), database(t)
	installed(t, db)
	_, err := db.Exec(ctx, `INSERT INTO users(name,email_address,password_digest) VALUES ('Bea','bea@example.org','unused');
 INSERT INTO memberships(room_id,user_id) VALUES (1,2)`)
	check(t, err)
	s := chat.Sessions
	session, err := s.Create(ctx, db, s.UserID.Set(2), s.TokenDigest.Set("test"), s.UserAgent.Set("browser"), s.IPAddress.Set("127.0.0.1"))
	check(t, err)
	links, err := streamVerifier(testStreamKey, "")
	check(t, err)
	token, err := links.SignURL("gid://campfire/User/2", time.Time{})
	check(t, err)
	ada := chat.User{ID: 1}
	worker, err := buildWorker(db, web.Config{}, []string{"campfire.broadcast_unread"})
	check(t, err)
	log := cable.Postgres{DB: db}
	for _, change := range []string{"unchanged", "edit", "leave"} {
		pos, err := log.Head(ctx, chat.UnreadTopic(2))
		check(t, err)
		msg, err := ada.Post(ctx, db, 1, chat.Post{Attachables: links, Rich: true, Body: `Hi <action-text-attachment sgid="` + token + `"></action-text-attachment>`})
		check(t, err)
		_, err = db.Exec(ctx, `ALTER TABLE grail_cable.messages ADD CONSTRAINT reject_alert CHECK (topic NOT LIKE '%:unreads') NOT VALID`)
		check(t, err)
		if err := worker.Drain(ctx); !record.Constraint(err, record.CheckViolation, "reject_alert") {
			t.Fatalf("append failure: %v", err)
		}
		after, err := log.Head(ctx, chat.UnreadTopic(2))
		check(t, err)
		if after != pos {
			t.Fatal("rolled back event escaped")
		}
		switch change {
		case "edit":
			check(t, ada.EditMessage(ctx, db, 1, msg.ID, "Hi @Bea"))
		case "leave":
			_, err = db.Exec(ctx, "DELETE FROM memberships WHERE user_id=2")
			check(t, err)
		}
		tag, err := db.Exec(ctx, `ALTER TABLE grail_cable.messages DROP CONSTRAINT reject_alert;
 UPDATE grail_jobs.pending SET available_at=clock_timestamp()
 WHERE queue='campfire.broadcast_unread' AND attempts=1 AND failed_at IS NULL AND claim_token IS NULL`)
		check(t, err)
		if tag.RowsAffected() != 1 {
			t.Fatal("missing retry")
		}
		check(t, worker.Drain(ctx))
		entries, err := log.Read(ctx, chat.UnreadTopic(2), pos, 2)
		check(t, err)
		if change == "leave" {
			if len(entries) != 0 {
				t.Fatal("former member received activity")
			}
			continue
		}
		if len(entries) != 1 {
			t.Fatalf("%s: %d unread events", change, len(entries))
		}
		var notice chat.RoomNotice
		check(t, json.Unmarshal(entries[0].Payload, &notice))
		visible, alert, err := notice.Delivery(ctx, db, session, true, links)
		check(t, err)
		if !visible || alert != (change == "unchanged") {
			t.Fatalf("%s: visible=%t alert=%t", change, visible, alert)
		}
	}
}
