package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"os/exec"
	"strings"
	"testing"
	"time"

	"github.com/coder/websocket"
	"github.com/coder/websocket/wsjson"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
	"grail/actioncable"
	"grail/cable"
	"grail/examples/campfire/chat"
	"grail/examples/campfire/web"
	"grail/record"
)

const testStreamKey = "0123456789abcdef0123456789abcdef"
const testPreviousStreamKey = "xxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxx"

func liveServer(t *testing.T, db *pgxpool.Pool, origin string) string {
	t.Helper()
	ctx, cancel := context.WithTimeout(t.Context(), 40*time.Second)
	var hub cable.Hub
	stopped := make(chan struct{})
	go func() { defer close(stopped); hub.Listen(ctx, db.Config().ConnConfig) }()
	t.Cleanup(func() { cancel(); <-stopped })
	select {
	case <-hub.Ready():
	case <-ctx.Done():
		t.Fatal(ctx.Err())
	}
	server := httptest.NewUnstartedServer(nil)
	if origin == "" {
		origin = "http://" + server.Listener.Addr().String()
	}
	streams, err := streamVerifier(testStreamKey, testPreviousStreamKey)
	check(t, err)
	handler := web.Config{Cable: &hub, Origin: origin, Streams: streams}.Routes(db)
	server.Config.Handler = handler
	server.Start()
	t.Cleanup(func() {
		drain, stop := context.WithTimeout(context.Background(), 6*time.Second)
		defer stop()
		check(t, handler.Shutdown(drain))
	})
	t.Cleanup(server.Close)
	return server.URL
}

func socketServer(t *testing.T, db *pgxpool.Pool) func(*browser) *websocket.Conn {
	t.Helper()
	url := liveServer(t, db, web.Origin)
	ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
	t.Cleanup(cancel)
	return func(browser *browser) *websocket.Conn {
		headers := http.Header{"Origin": {web.Origin}}
		if browser != nil {
			headers.Set("Cookie", browser.cookies["session_token"].String())
		}
		ws, _, err := websocket.Dial(ctx, "ws"+strings.TrimPrefix(url, "http")+"/cable", &websocket.DialOptions{HTTPHeader: headers, Subprotocols: []string{actioncable.Protocol}})
		check(t, err)
		t.Cleanup(func() { ws.CloseNow() })
		return ws
	}
}

func TestRoomChannel(t *testing.T) {
	t.Parallel()
	db := database(t)
	browser, _ := installed(t, db)
	ctx := t.Context()
	dial := socketServer(t, db)
	read := func(ws *websocket.Conn, want string, id string) string {
		t.Helper()
		for {
			var f struct {
				Type, Identifier, Reason string
				Message                  any
				Reconnect                bool
			}
			check(t, wsjson.Read(ctx, ws, &f))
			if f.Type == "ping" {
				continue
			}
			if f.Type != want || f.Identifier != id {
				t.Fatal(f)
			}
			if want == "" && f.Message != "refresh" {
				t.Fatal("expected only a refresh signal", f)
			}
			if want == "disconnect" && (f.Reconnect) {
				t.Fatal(f)
			}
			return f.Reason
		}
	}
	if reason := read(dial(nil), "disconnect", ""); reason != "unauthorized" {
		t.Fatal(reason)
	}
	ws := dial(browser)
	read(ws, "welcome", "")
	subscribe := func(ws *websocket.Conn, id string) {
		check(t, wsjson.Write(ctx, ws, map[string]string{"command": "subscribe", "identifier": id}))
	}
	const room = `{"channel":"RoomChannel","room_id":"1"}`
	const missing = `{"channel":"RoomChannel","room_id":9999}`
	subscribe(ws, missing)
	read(ws, "reject_subscription", missing)
	subscribe(ws, room)
	read(ws, "confirm_subscription", room)
	read(ws, "", room)
	u := chat.User{ID: 1}
	_, err := u.Post(ctx, db, 1, chat.Post{Body: "private message"})
	check(t, err)
	read(ws, "", room)
	check(t, chat.RemoveRoom(ctx, db, u, 1, false))
	read(ws, "reject_subscription", room)
	again := dial(browser)
	read(again, "welcome", "")
	subscribe(again, room)
	read(again, "reject_subscription", room)
	expect(t, browser.request("/session", url.Values{"_method": {"DELETE"}}, nil), 302, "/")
	for _, socket := range []*websocket.Conn{ws, again} {
		if reason := read(socket, "disconnect", ""); reason != "remote" {
			t.Fatal(reason)
		}
	}
}

func TestControlRetention(t *testing.T) {
	t.Parallel()
	db := database(t)
	ctx := t.Context()
	installed(t, db)
	session, err := chat.Sessions.First(ctx, db)
	check(t, err)
	lease, err := session.Visit(ctx, db, 1)
	check(t, err)
	check(t, lease.Typing(ctx, db))
	_, err = db.Exec(ctx, "UPDATE room_connections SET expires_at=now()-interval '1 minute'")
	check(t, err)
	visible, err := lease.Typists(ctx, db)
	check(t, err)
	if len(visible) != 0 {
		t.Fatal(visible)
	}
	active, err := session.Visit(ctx, db, 1)
	check(t, err)
	check(t, active.Refresh(ctx, db))
	scheduler, err := maintenance()
	check(t, err)
	check(t, scheduler.Sync(ctx, db))
	log := cable.Postgres{DB: db}
	id := actioncable.RemoteID("expired")
	check(t, id.Disconnect(ctx, log, false))
	// More than a trim page must drain through a transactional continuation.
	batch := make([]cable.Broadcast, 501)
	for i := range batch {
		batch[i].Topic = "another-topic"
	}
	check(t, log.BroadcastBatch(ctx, batch))
	_, err = db.Exec(ctx, `UPDATE grail_cable.messages SET created_at=now()-interval '2 days';
 UPDATE grail_jobs.recurring_tasks SET next_at=now()`)
	check(t, err)
	check(t, id.Disconnect(ctx, log, true))
	n, err := scheduler.Tick(ctx, db)
	check(t, err)
	if n != 2 {
		t.Fatal(n)
	}
	worker, err := buildWorker(db, web.Config{}, []string{"campfire.trim_cable"})
	check(t, err)
	check(t, worker.Drain(ctx))
	var remaining int
	check(t, db.QueryRow(ctx, "SELECT count(*) FROM room_connections").Scan(&remaining))
	if remaining != 1 {
		t.Fatal(remaining)
	}
	check(t, db.QueryRow(ctx, "SELECT count(*) FROM room_connections WHERE activity='present'").Scan(&remaining))
	if remaining != 1 {
		t.Fatal("active visit removed")
	}
	check(t, db.QueryRow(ctx, "SELECT count(*) FROM grail_cable.messages").Scan(&remaining))
	if remaining != 1 {
		t.Fatal(remaining)
	}
	var pos int
	check(t, db.QueryRow(ctx, "SELECT position FROM grail_cable.messages").Scan(&pos))
	if pos != 2 {
		t.Fatal(pos)
	}
}

func TestPresenceAndTyping(t *testing.T) {
	t.Parallel()
	db := database(t)
	ada, join := installed(t, db)
	bea := newBrowser(web.Routes(db))
	expect(t, bea.request(join, nil, nil), 200, "")
	signupData := signup()
	signupData.Set("user[name]", "Bea")
	signupData.Set("user[email_address]", "bea@example.org")
	expect(t, bea.request(join, signupData, nil), 302, "/")
	ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
	defer cancel()
	dial := socketServer(t, db)
	one, two, observer := dial(ada), dial(ada), socketServer(t, db)(bea)
	read := func(ws *websocket.Conn, kind, id string) json.RawMessage {
		t.Helper()
		for {
			var f struct {
				Type, Identifier string
				Message          json.RawMessage
			}
			check(t, wsjson.Read(ctx, ws, &f))
			if f.Type == "ping" {
				continue
			}
			if f.Type != kind || f.Identifier != id {
				t.Fatalf("expected %s %s, got %+v", kind, id, f)
			}
			return f.Message
		}
	}
	send := func(ws *websocket.Conn, cmd, id, data string) {
		t.Helper()
		check(t, wsjson.Write(ctx, ws, map[string]string{"command": cmd, "identifier": id, "data": data}))
	}
	subscribe := func(ws *websocket.Conn, id string) {
		t.Helper()
		send(ws, "subscribe", id, "")
		read(ws, "confirm_subscription", id)
	}
	for _, ws := range []*websocket.Conn{one, two, observer} {
		read(ws, "welcome", "")
	}
	const presence = `{"channel":"PresenceChannel","room_id":1}`
	const typing = `{"channel":"TypingNotificationsChannel","room_id":1}`
	const reads = `{"channel":"ReadRoomsChannel","user_id":2}`
	const missing = `{"channel":"PresenceChannel","room_id":777}`
	send(one, "subscribe", missing, "")
	read(one, "reject_subscription", missing)
	post := func() {
		t.Helper()
		_, err := (chat.User{ID: 2}).Post(ctx, db, 1, chat.Post{Body: "hello"})
		check(t, err)
	}
	state := func(count int, unread bool) {
		t.Helper()
		var n int
		var flag bool
		check(t, db.QueryRow(ctx, `SELECT (SELECT count(*) FROM room_connections WHERE activity='present' AND expires_at>now()),unread_at IS NOT NULL FROM memberships WHERE user_id=1 AND room_id=1`).Scan(&n, &flag))
		if n != count || flag != unread {
			t.Fatalf("have %d tabs unread=%v, want %d unread=%v", n, flag, count, unread)
		}
	}
	post()
	state(0, true)
	subscribe(one, reads)
	subscribe(one, presence)
	var receipt struct {
		Room int64 `json:"room_id"`
		At   float64
	}
	check(t, json.Unmarshal(read(one, "", reads), &receipt))
	if receipt.Room != 1 || receipt.At <= 0 {
		t.Fatal(receipt)
	}
	state(1, false)
	subscribe(two, presence)
	read(one, "", reads)
	state(2, false)
	send(two, "message", presence, `{"action":"absent"}`)
	send(two, "message", presence, `{"action":"absent"}`)
	subscribe(two, typing) // The confirmation follows both actions.
	post()
	state(1, false)
	_, err := db.Exec(ctx, "UPDATE room_connections SET expires_at=now()-interval '1 second'")
	check(t, err)
	post()
	state(0, true)
	send(one, "message", presence, `{"action":"refresh"}`)
	subscribe(one, typing)
	state(1, true)
	send(one, "message", presence, `{"action":"present"}`)
	read(one, "", reads)
	state(1, false)
	subscribe(observer, typing)
	for _, action := range []string{"start", "stop"} {
		send(two, "message", typing, `{"action":"`+action+`","user":{"id":2,"name":"forged"}}`)
		for _, ws := range []*websocket.Conn{observer, one, two} {
			var event struct {
				Action string
				User   chat.Typist
			}
			check(t, json.Unmarshal(read(ws, "", typing), &event))
			if event.Action != action || event.User.ID != 1 || event.User.Name != "Ada" {
				t.Fatal(event)
			}
		}
	}
	send(one, "unsubscribe", presence, "")
	send(one, "subscribe", missing, "")
	read(one, "reject_subscription", missing)
	state(0, false)
	_, err = db.Exec(ctx, "DELETE FROM memberships WHERE user_id=2 AND room_id=1")
	check(t, err)
	read(observer, "reject_subscription", typing)
	send(observer, "subscribe", typing, "")
	read(observer, "reject_subscription", typing)
}

func TestLiveBrowsers(t *testing.T) {
	t.Parallel()
	if os.Getenv("GRAIL_PLAYWRIGHT") == "" {
		t.Skip("set GRAIL_PLAYWRIGHT to an absolute playwright-core package path with Chrome installed")
	}
	db := database(t)
	url := liveServer(t, db, "")
	worker, err := buildWorker(db, web.Config{}, []string{"campfire.broadcast_unread"})
	check(t, err)
	worker.OnError = func(err error) { t.Errorf("unread worker: %v", err) }
	ctx, cancel := context.WithTimeout(t.Context(), 35*time.Second)
	done := make(chan error, 1)
	go func() { done <- worker.Run(ctx) }()
	defer func() { cancel(); check(t, <-done) }()
	// Drive the retained control stream without exposing a control endpoint
	// in the application or invalidating the browser's session.
	control := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		session, err := chat.Sessions.Where(chat.Sessions.UserID.Eq(2)).First(r.Context(), db)
		if err == nil {
			id := actioncable.RemoteID(fmt.Sprintf("campfire/session/%d", session.ID))
			err = id.Disconnect(r.Context(), cable.Postgres{DB: db}, r.URL.Path == "/restart")
		}
		if err != nil {
			http.Error(w, err.Error(), http.StatusInternalServerError)
			return
		}
		w.WriteHeader(http.StatusNoContent)
	}))
	defer control.Close()
	if output, err := exec.CommandContext(ctx, "node", "testdata/live.mjs", url, control.URL).CombinedOutput(); err != nil {
		t.Fatalf("live browsers: %v\n%s", err, output)
	}
}

func TestVisitCannotSurviveRejoin(t *testing.T) {
	t.Parallel()
	db := database(t)
	installed(t, db)
	ctx := t.Context()
	session, err := chat.Sessions.First(ctx, db)
	check(t, err)
	old, err := session.Visit(ctx, db, 1)
	check(t, err)
	check(t, old.Present(ctx, db))
	_, err = db.Exec(ctx, "DELETE FROM memberships WHERE user_id=1 AND room_id=1")
	check(t, err)
	_, err = chat.Memberships.Create(ctx, db, chat.Memberships.UserID.Set(1), chat.Memberships.RoomID.Set(1))
	check(t, err)
	for _, action := range []func(context.Context, record.DB) error{old.Present, old.Refresh, old.Typing} {
		if err := action(ctx, db); !errors.Is(err, pgx.ErrNoRows) {
			t.Fatalf("revoked visit returned %v", err)
		}
	}
	fresh, err := session.Visit(ctx, db, 1)
	check(t, err)
	check(t, fresh.Typing(ctx, db))
	check(t, old.Leave(ctx, db))
	hidden, err := old.Typists(ctx, db)
	check(t, err)
	shown, err := fresh.Typists(ctx, db)
	check(t, err)
	if len(hidden) != 0 || len(shown) != 1 {
		t.Fatal(hidden, shown)
	}
}

func TestBrowserSending(t *testing.T) { runBrowser(t, "sending") }

func TestBrowserComposer(t *testing.T) { runBrowser(t, "composer") }

func TestBrowserMessageEscaping(t *testing.T) { runBrowser(t, "message_escaping") }

func TestBrowserBoosts(t *testing.T) { runBrowser(t, "boosts") }

func TestBrowserReply(t *testing.T) { runBrowser(t, "reply") }

func TestBrowserSharing(t *testing.T) { runBrowser(t, "sharing") }

func TestBrowserAudio(t *testing.T) { runBrowser(t, "audio") }

func TestBrowserAppearance(t *testing.T) { runBrowser(t, "appearance") }

func TestBrowserUploads(t *testing.T) { runBrowser(t, "uploads") }

func TestBrowserPaste(t *testing.T) { runBrowser(t, "paste") }

func TestBrowserPresence(t *testing.T) {
	db := browserDatabase(t)
	// Observe committed state outside the app, including leases from old sockets.
	probe := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var count int
		var unread bool
		err := db.QueryRow(r.Context(), `SELECT (SELECT count(*) FROM room_connections c
		 WHERE c.membership_id=m.id AND c.activity='present' AND c.expires_at>clock_timestamp()),
		 m.unread_at IS NOT NULL FROM memberships m WHERE m.user_id=2 AND m.room_id=1`).Scan(&count, &unread)
		if err != nil {
			http.Error(w, err.Error(), http.StatusInternalServerError)
			return
		}
		fmt.Fprintf(w, "%d %t", count, unread)
	}))
	defer probe.Close()
	browserScenario(t, db, "presence", probe.URL)
}

func TestBrowserReconnect(t *testing.T) { runBrowser(t, "reconnect") }

func TestBrowserCatchUp(t *testing.T) { runBrowser(t, "catchup") }

func TestBrowserReconciliation(t *testing.T) { runBrowser(t, "reconcile") }

func TestBrowserPasswordReset(t *testing.T) {
	db := browserDatabase(t)
	installed(t, db)
	check(t, chat.RequestPasswordReset(t.Context(), db, "ada@example.org"))
	link := deliverResets(t, db, 1)[0]
	browserScenario(t, db, "password_reset", link)
}

func runBrowser(t *testing.T, scenario string) {
	t.Helper()
	browserScenario(t, browserDatabase(t), scenario, "")
}

func browserDatabase(t *testing.T) *pgxpool.Pool {
	t.Helper()
	if os.Getenv("GRAIL_PLAYWRIGHT") == "" {
		t.Skip("set GRAIL_PLAYWRIGHT to an absolute playwright-core package path with Chrome installed")
	}
	return database(t)
}

func browserScenario(t *testing.T, db *pgxpool.Pool, scenario, input string) {
	t.Helper()
	url := liveServer(t, db, "")
	ctx, cancel := context.WithTimeout(t.Context(), 30*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, "node", "testdata/"+scenario+".mjs", url)
	cmd.Stdin = strings.NewReader(input)
	if output, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("%s: %v\n%s", scenario, err, output)
	}
}
