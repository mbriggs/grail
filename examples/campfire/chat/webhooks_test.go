package chat

import (
	"bytes"
	"context"
	"crypto/tls"
	"database/sql"
	"encoding/json"
	"errors"
	"io"
	"log/slog"
	"net"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"sync/atomic"
	"syscall"
	"testing"
	"testing/iotest"
	"time"

	"github.com/mbriggs/grail/cable"
	"github.com/mbriggs/grail/examples/campfire/accounts"
	"github.com/mbriggs/grail/examples/campfire/internal/events"
	"github.com/mbriggs/grail/internal/testcases"
	"github.com/mbriggs/grail/job"
	"github.com/mbriggs/grail/job/jobtest"
	"github.com/mbriggs/grail/record"
	"github.com/mbriggs/grail/record/sqlite"
	"github.com/mbriggs/grail/report"
	"github.com/mbriggs/grail/testdb"
)

func webhookRoom(t *testing.T, endpoint string) (*sql.DB, int64, string) {
	t.Helper()
	ctx := t.Context()
	db, _ := presenceDB(t)
	records := sqlite.Wrap(db)
	db.SetMaxOpenConns(1)
	if err := accounts.CreateBot(ctx, records, 1, accounts.BotEdit{Name: new("Bender"), WebhookURL: endpoint}); err != nil {
		t.Fatal(err)
	}
	room, err := (RoomChange{Type: Direct, Users: []int64{3}}).Save(ctx, events.Store{DB: records}, 1, 0)
	if err != nil {
		t.Fatal(err)
	}
	list, err := (UserSearch{RoomID: 1, Query: "Bender"}).Suggestions(ctx, records, 1)
	if err != nil || len(list.Users) != 1 {
		t.Fatal("missing bot", err)
	}
	return db, room.ID, `<action-text-attachment sgid="` + list.Users[0].Token + `"></action-text-attachment>`
}

func hookRender(p Post) ([]byte, error) { return []byte(string(p.Body.HTML) + p.Filename), nil }

func TestWebhookCaption(t *testing.T) {
	t.Parallel()
	ctx := t.Context()
	db, room, mention := webhookRoom(t, "https://bot.example/messages")
	records := sqlite.Wrap(db)
	d := Draft{File: upload("report.txt", []byte("report"))}
	if _, err := d.Publish(ctx, events.Store{DB: records}, room, 1, hookRender); err != nil {
		t.Fatal(err)
	}
	// Imported markup can have a blank caption even on a nonempty row.
	// Decide whether to use the filename before removing the recipient.
	for _, tc := range []struct{ source, want string }{
		{"<div>&nbsp;</div>", "report.txt"},
		{"<p> Ready </p>", "Ready"},
		{mention, ""},
	} {
		if _, err := db.ExecContext(t.Context(), "UPDATE messages SET body=? WHERE id=1", tc.source); err != nil {
			t.Fatal(err)
		}
		// Updating the source cancels the previous delivery.
		var delivery int64
		if err := db.QueryRowContext(t.Context(), "INSERT INTO webhook_deliveries(message_id,room_id,bot_id) VALUES(1,?,3) RETURNING id", room).Scan(&delivery); err != nil {
			t.Fatal(err)
		}
		req, err := loadWebhook(ctx, records, delivery)
		if err != nil || req.payload.Message.Body.Plain != tc.want {
			t.Fatalf("got %q, want %q: %v", req.payload.Message.Body.Plain, tc.want, err)
		}
	}
}

func TestBlankWebhook(t *testing.T) {
	t.Parallel()
	db, direct, mention := webhookRoom(t, "")
	records := sqlite.Wrap(db)
	for room, text := range map[int64]string{1: mention, direct: "ping"} {
		if _, err := (Draft{Body: text}).Publish(t.Context(), events.Store{DB: records}, room, 1, hookRender); err != nil {
			t.Fatal(err)
		}
	}
	poll, registerErr := Webhooks(records, 1024, hookRender)
	if registerErr != nil {
		t.Fatal(registerErr)
	}
	if ok, err := poll(t.Context()); err != nil || ok {
		t.Fatal("queued webhook with no URL", ok, err)
	}
}

func TestWebhookDelivery(t *testing.T) {
	t.Parallel()
	ctx := t.Context()
	requests := make(chan []byte, 4)
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		b, err := io.ReadAll(r.Body)
		if err != nil || r.Method != "POST" || r.Header.Get("Content-Type") != "application/json" {
			t.Error("bad webhook", err)
		}
		requests <- b
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		testcases.WriteString(t, w, "<strong>Hi!</strong>")
	}))
	defer server.Close()
	db, direct, mention := webhookRoom(t, server.URL)
	records := sqlite.Wrap(db)
	bot, err := accounts.BotCredentials.Find(ctx, records, 3)
	if err != nil {
		t.Fatal(err)
	}
	post := func(room, user int64, text string) {
		t.Helper()
		if _, publishErr := (Draft{Body: text}).Publish(ctx, events.Store{DB: records}, room, user, hookRender); publishErr != nil {
			t.Fatal(publishErr)
		}
	}
	poll, registerErr := Webhooks(records, 1024, hookRender)
	if registerErr != nil {
		t.Fatal(registerErr)
	}
	drain := func(want bool) {
		t.Helper()
		if ok, pollErr := poll(ctx); ok != want || pollErr != nil {
			t.Fatalf("processed %v want %v: %v", ok, want, pollErr)
		}
	}
	post(1, 1, "@Bender")
	post(1, 3, mention)
	post(direct, 3, "my own post")
	drain(false)
	post(1, 1, mention+"  Hello @Bender "+mention)
	var payload []byte
	if scanErr := db.QueryRowContext(t.Context(), "SELECT payload FROM grail_jobs_pending WHERE queue='bots.webhook'").Scan(&payload); scanErr != nil || string(payload) != "1" {
		t.Fatal("job should contain only the delivery ID", scanErr)
	}
	drain(true)
	drain(false)
	if len(requests) != 1 {
		t.Fatal("expected one webhook", len(requests))
	}
	var got struct {
		User struct {
			Name string
			ID   int64
		}
		Room struct {
			Name *string
			Path string
			API  string `json:"api_path"`
			ID   int64
		}
		Message struct {
			Body struct{ HTML, Plain string }
			Path string
			ID   int64
		}
	}
	if decodeErr := json.Unmarshal(<-requests, &got); decodeErr != nil {
		t.Fatal(decodeErr)
	}
	if got.User.ID != 1 || got.User.Name != "Ada" || got.Room.ID != 1 || got.Room.Name == nil || *got.Room.Name == "" || got.Room.API != "/rooms/1/bot/messages" || got.Room.Path != "/rooms/1/"+bot.Key()+"/messages" || got.Message.ID != 4 || got.Message.Path != "/rooms/1/@4" || got.Message.Body.Plain != "Hello @Bender" || !strings.Contains(got.Message.Body.HTML, "Bender") || strings.Contains(got.Message.Body.HTML, "sgid") {
		t.Fatalf("unexpected payload for %d: %+v", got.Room.ID, got.Message)
	}
	reply, err := Messages.Find(ctx, records, 5)
	if err != nil || reply.CreatorID != 3 || reply.Body != "<strong>Hi!</strong>" {
		t.Fatal(reply, err)
	}
	if finishWebhookErr := finishWebhook(ctx, records, 1, Draft{Body: "duplicate"}, hookRender); finishWebhookErr != nil {
		t.Fatal(finishWebhookErr)
	}
	post(direct, 1, "direct")
	drain(true)
	drain(false)
	if len(requests) != 1 {
		t.Fatal("direct reply loop or missing delivery")
	}
	// Reuse the shared room result. An omitted name would retain its value.
	if decodeErr := json.Unmarshal(<-requests, &got); decodeErr != nil || got.Message.ID != 6 || got.Room.ID != direct || got.Message.Body.Plain != "direct" {
		t.Fatal("wrong direct payload", decodeErr)
	}
	if got.Room.Name != nil {
		t.Fatalf("direct webhook room name = %q, want null", *got.Room.Name)
	}
	events, err := (cable.Log{DB: records}).Read(ctx, Topic(direct), 0, 10)
	if err != nil || len(events) != 3 || string(events[2].Payload) != "<strong>Hi!</strong>" {
		t.Fatal("broadcast", len(events), err)
	}
}

func TestWebhookCancellation(t *testing.T) {
	t.Parallel()
	for _, change := range []struct{ name, sql string }{
		{"key", "UPDATE bot_credentials SET token='changed'"},
		{"endpoint", "UPDATE bot_credentials SET webhook_url=''"},
		{"membership", "DELETE FROM memberships WHERE user_id=3 AND room_id=1; INSERT INTO memberships(user_id,room_id) VALUES(3,1)"},
		{"edit", "UPDATE messages SET body='changed'"},
		{"move", "UPDATE messages SET room_id=(SELECT id FROM rooms WHERE type='Rooms::Direct')"},
		{"attachment", "DELETE FROM message_files"},
		{"delete", "DELETE FROM messages"},
		{"bot", "DELETE FROM bot_credentials"},
	} {
		t.Run(change.name, func(t *testing.T) {
			ctx := t.Context()
			var calls atomic.Int32
			db, _, mention := webhookRoom(t, "")
			records := sqlite.Wrap(db)
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				calls.Add(1)
				if _, err := db.ExecContext(r.Context(), change.sql); err != nil {
					t.Error(err)
				}
				w.Header().Set("Content-Type", "text/plain")
				testcases.WriteString(t, w, "late")
			}))
			defer server.Close()
			if err := accounts.UpdateBot(ctx, records, 1, 3, accounts.BotEdit{Name: new("Bender"), WebhookURL: server.URL}); err != nil {
				t.Fatal(err)
			}
			for range 2 {
				if _, err := (Draft{Body: mention + " do it"}).Publish(ctx, events.Store{DB: records}, 1, 1, hookRender); err != nil {
					t.Fatal(err)
				}
			}
			if change.name == "attachment" {
				if _, err := db.ExecContext(t.Context(), "INSERT INTO message_files(message_id,filename) SELECT id,'report.txt' FROM messages"); err != nil {
					t.Fatal(err)
				}
			}
			poll, registerErr := Webhooks(records, 1024, hookRender)
			if registerErr != nil {
				t.Fatal(registerErr)
			}
			for range 2 {
				if ok, err := poll(ctx); !ok || err != nil {
					t.Fatal(ok, err)
				}
			}
			if exists, err := Messages.Where(Messages.CreatorID.Eq(3)).Exists(ctx, records); err != nil || exists || calls.Load() != 1 {
				t.Fatal("revoked bot received or posted", calls.Load(), exists, err)
			}
			if pending, err := WebhookDeliveries.Exists(ctx, records); err != nil || pending {
				t.Fatal("stale delivery retained", pending, err)
			}
		})
	}
}

func TestWebhookReplies(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name, media, body string
		want              string
		code              int
	}{
		{name: "text", media: "text/plain; charset=utf-8", body: "Hello back!", code: 200, want: "Hello back!"},
		{name: "empty text", media: "text/html; charset=utf-8", body: "", code: 200, want: ""},
		{name: "blank", media: "text/html", body: " \r\n", code: 200, want: ""},
		{name: "long blank text", media: "text/plain", body: strings.Repeat(" ", 70<<10), code: 200, want: ""},
		{name: "late text", media: "text/html", body: strings.Repeat(" ", 70<<10) + "x", code: 200, want: "Failed to respond"},
		{name: "stripped", media: "text/html", body: "<script>ignored()</script>", code: 200, want: ""},
		{name: "empty", media: "image/jpeg", body: "", code: 200, want: ""},
		{name: "blank file", media: "image/jpeg", body: " \t\n\v\f\r", code: 200, want: ""},
		{name: "long blank file", media: "image/jpeg", body: strings.Repeat(" ", 12), code: 200, want: ""},
		{name: "leading whitespace", media: "image/jpeg", body: " \r\nabc ", code: 200, want: "attachment.jpeg"},
		{name: "non-ASCII bytes", media: "image/jpeg", body: "\u00a0", code: 200, want: "attachment.jpeg"},
		{name: "late data", media: "image/jpeg", body: strings.Repeat(" ", 12) + "a", code: 200, want: "Failed to respond with a file larger than 10 Bytes"},
		{name: "ignored", media: "text/plain", body: "error", code: 500, want: ""},
		{name: "unknown", media: "application/x-grail-test", body: "unknown", code: 200, want: "attachment.bin"},
		{name: "missing type", media: "", body: "unknown", code: 200, want: ""},
		{name: "invalid type", media: "bad", body: "unknown", code: 200, want: ""},
		{name: "markdown", media: "text/markdown; charset=utf-8", body: "hello", code: 200, want: "attachment.md"},
		{name: "audio", media: "audio/mpeg", body: "song", code: 200, want: "attachment.mp3"},
		{name: "video", media: "video/mp4", body: "clip", code: 200, want: "attachment.mp4"},
		{name: "alias", media: "application/problem+json", body: "{}", code: 200, want: "attachment.json"},
		{name: "large unknown", media: "application/x-grail-test", body: "12345678901", code: 200, want: "Failed to respond with a file larger than 10 Bytes"},
		{name: "large untyped", media: "", body: "12345678901", code: 200, want: "Failed to respond with a file larger than 10 Bytes"},
		{name: "accepted", media: "text/plain", body: "wait", code: 202, want: ""},
		{name: "redirect", media: "text/plain", body: "redirect", code: 307, want: ""},
		{name: "file", media: "image/jpeg", body: "1234567890", code: 200, want: "attachment.jpeg"},
		{name: "large", media: "image/jpeg", body: "12345678901", code: 200, want: "Failed to respond with a file larger than 10 Bytes"},
		{name: "encoded", media: "text/plain", body: "\xff", code: 200, want: "Failed to respond"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			ctx := t.Context()
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if r.URL.Path != "/" {
					t.Error("followed a redirect containing the credential")
					return
				}
				w.Header().Set("Content-Type", tc.media)
				w.Header().Set("Location", "/other")
				w.WriteHeader(tc.code)
				testcases.WriteString(t, w, tc.body)
			}))
			defer server.Close()
			db, room, _ := webhookRoom(t, server.URL)
			records := sqlite.Wrap(db)
			if _, err := (Draft{Body: "hi"}).Publish(ctx, events.Store{DB: records}, room, 1, hookRender); err != nil {
				t.Fatal(err)
			}
			poll, registerErr := Webhooks(records, 10, hookRender)
			if registerErr != nil {
				t.Fatal(registerErr)
			}
			if ok, err := poll(ctx); !ok || err != nil {
				t.Fatal(ok, err)
			}
			if ok, err := poll(ctx); ok || err != nil {
				t.Fatal("loop", ok, err)
			}
			if found, err := WebhookDeliveries.Exists(ctx, records); err != nil || found {
				t.Fatal("unconsumed delivery", err)
			}
			posts, err := (History{Room: room, Viewer: 1}).Page(ctx, records)
			if err != nil {
				t.Fatal(err)
			}
			if tc.want == "" {
				if len(posts) != 1 {
					t.Fatal("unexpected reply", posts)
				}
				return
			}
			if len(posts) != 2 || posts[1].CreatorID != 3 || posts[1].Body.Text+posts[1].Filename != tc.want {
				t.Fatal("reply", posts)
			}
			if strings.HasPrefix(tc.want, "attachment.") {
				_, r, err := (MessageRef{Room: room, Viewer: accounts.Viewer{UserID: 1}, ID: posts[1].ID}).Attachment("").File(ctx, records)
				if err != nil {
					t.Fatal(err)
				}
				if b, err := io.ReadAll(r); err != nil || string(b) != tc.body {
					t.Fatal(b, err)
				}
			}
		})
	}
}

func TestWebhookFailureLog(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		cause error
		want  string
	}{
		{&net.OpError{Op: "dial", Err: syscall.ECONNREFUSED}, "connection_refused"},
		{&net.DNSError{Name: "private", Err: "missing"}, "dns"},
		{context.DeadlineExceeded, "timeout"},
		{io.EOF, "eof"},
		{&tls.CertificateVerificationError{Err: errors.New("private")}, "certificate"},
		{errors.New("private"), "other"},
	} {
		var buf bytes.Buffer
		logger := slog.New(slog.NewJSONHandler(&buf, nil))
		ctx := report.WithSubscriber(t.Context(), "log", report.Log(logger, "webhook_failure"))
		reply, err := webhookFailure(ctx, &url.Error{Op: "POST", URL: "https://private/path", Err: tc.cause})
		want := "Failed to respond"
		if tc.want == "timeout" {
			want = "Failed to respond within 7 seconds"
		}
		if reply.Body != want {
			t.Errorf("%s reply = %q, want %q", tc.want, reply.Body, want)
		}
		var event struct {
			Reason string `json:"webhook_failure"`
		}
		if err != nil || json.Unmarshal(buf.Bytes(), &event) != nil || event.Reason != tc.want || strings.Contains(buf.String(), "private") {
			t.Errorf("want %s, got %s, err=%v", tc.want, buf.String(), err)
		}
	}
}

func TestWebhookFailure(t *testing.T) {
	t.Parallel()
	var reported int
	ctx := report.WithSubscriber(t.Context(), "test", func(_ context.Context, e report.Event) {
		reported++
		if strings.Contains(e.Err.Error(), "private") || e.Source != "campfire.webhook" {
			t.Fatal("unsafe report")
		}
	})
	for _, test := range []struct {
		cause error
		want  string
	}{
		{context.DeadlineExceeded, "Failed to respond within 7 seconds"},
		{io.ErrUnexpectedEOF, "Failed to respond"},
	} {
		reply, err := webhookFailure(ctx, &url.Error{Op: "POST", URL: "http://private", Err: test.cause})
		if err != nil || reply.Body != test.want {
			t.Fatal(reply, err)
		}
	}
	cancelled, cancel := context.WithCancel(ctx)
	cancel()
	reply, err := webhookFailure(cancelled, context.Canceled)
	if !errors.Is(err, context.Canceled) || reply.Body != "" || reported != 2 {
		t.Fatal(reply, err, reported)
	}
	// A broken response after a long blank prefix isn't an acknowledgement.
	brokenText := func() io.Reader {
		return io.MultiReader(strings.NewReader(strings.Repeat(" ", MaxMessageBody+2)), iotest.ErrReader(io.ErrUnexpectedEOF))
	}
	if reply, err := webhookText(ctx, brokenText()); err != nil || reply.Body != "Failed to respond" {
		t.Fatal(reply, err)
	}
	if reply, err := webhookText(cancelled, brokenText()); !errors.Is(err, context.Canceled) || reply.Body != "" {
		t.Fatal(reply, err)
	}
	for _, kind := range []string{"image/jpeg", "application/x-grail-test"} {
		broken := func() io.Reader {
			return io.MultiReader(strings.NewReader("    "), iotest.ErrReader(io.ErrUnexpectedEOF))
		}
		reply, err := webhookFile(ctx, broken(), kind, 2)
		if err != nil || reply.Body != "Failed to respond" || reply.File != nil {
			t.Fatal(kind, reply, err)
		}
		reply, err = webhookFile(cancelled, broken(), kind, 2)
		if !errors.Is(err, context.Canceled) || reply.Body != "" || reply.File != nil {
			t.Fatal(kind, reply, err)
		}
	}
}

func TestWebhookAtomicity(t *testing.T) {
	t.Parallel()
	ctx := t.Context()
	db, room, _ := webhookRoom(t, "http://example.invalid")
	records := sqlite.Wrap(db)
	store := events.Store{DB: records}
	fault := errors.New("failed template")
	reject := func(Post) ([]byte, error) { return nil, fault }
	d := Draft{Body: "new"}
	if _, err := d.Publish(ctx, store, room, 1, reject); !errors.Is(err, fault) {
		t.Fatal(err)
	}
	var n int
	if err := db.QueryRowContext(t.Context(), "SELECT count(*) FROM grail_jobs_pending WHERE queue='bots.webhook'").Scan(&n); err != nil || n != 0 {
		t.Fatal("orphaned job", n, err)
	}
	if _, err := d.Publish(ctx, store, room, 1, hookRender); err != nil {
		t.Fatal(err)
	}
	id, err := WebhookDeliveries.First(ctx, records)
	if err != nil {
		t.Fatal(err)
	}
	reply := Draft{Body: "reply"}
	if err := finishWebhook(ctx, records, id.ID, reply, reject); !errors.Is(err, fault) {
		t.Fatal(err)
	}
	if ok, err := WebhookDeliveries.Exists(ctx, records); !ok || err != nil {
		t.Fatal("lost delivery", err)
	}
	for range 2 {
		if err := finishWebhook(ctx, records, id.ID, reply, hookRender); err != nil {
			t.Fatal(err)
		}
	}
	if count, err := Messages.Count(ctx, records); err != nil || count != 2 {
		t.Fatal(count, err)
	}
}

func TestWebhookPlan(t *testing.T) {
	t.Parallel()
	db, _ := presenceDB(t)
	plan := testdb.SQLiteReadPlan(t, db, func(reader sqlite.DB) error {
		_, err := mentionedWebhooks(t.Context(), sqlite.Wrap(reader), 1, 1, 1, []string{"3", "3"})
		return err
	})
	if !strings.Contains(plan, "room_id=? AND user_id=?") {
		t.Fatal(plan)
	}
}

// Replay an external POST across both database commits. A bot can receive
// the request again before the reply commits. A lost queue acknowledgement
// after that commit must not send the request again.
func TestWebhookRecovery(t *testing.T) {
	t.Parallel()
	ctx := t.Context()
	var calls atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var payload webhookPayload
		if err := json.NewDecoder(r.Body).Decode(&payload); err != nil || payload.Message.ID != 1 {
			t.Error("unexpected webhook message", payload.Message.ID, err)
		}
		calls.Add(1)
		w.Header().Set("Content-Type", "text/plain")
		testcases.WriteString(t, w, "pong")
	}))
	defer server.Close()
	db, room, _ := webhookRoom(t, server.URL)
	records := sqlite.Wrap(db)
	if _, err := (Draft{Body: "ping"}).Publish(ctx, events.Store{DB: records}, room, 1, hookRender); err != nil {
		t.Fatal(err)
	}
	poll, registerErr := Webhooks(records, 1024, hookRender)
	if registerErr != nil {
		t.Fatal(registerErr)
	}
	fail := func(q string, advance func(testing.TB, record.DB, job.Queue[int64]) int64) {
		t.Helper()
		if _, err := db.ExecContext(ctx, q); err != nil {
			t.Fatal(err)
		}
		if ok, err := poll(ctx); !ok || err == nil || !strings.Contains(err.Error(), "lost write") {
			t.Fatalf("expected a failed write: worked=%v, err=%v", ok, err)
		}
		// Advance only the affected job past its retry delay or lease.
		if _, err := db.ExecContext(ctx, "DROP TRIGGER interrupt"); err != nil {
			t.Fatal(err)
		}
		if n := advance(t, records, hooks); n != 1 {
			t.Fatalf("advanced %d jobs, want 1", n)
		}
	}
	fail(`CREATE TRIGGER interrupt BEFORE INSERT ON grail_cable_messages
 BEGIN SELECT RAISE(ABORT,'lost write'); END`, jobtest.MakeDue)
	if n, err := Messages.Count(ctx, records); err != nil || n != 1 {
		t.Fatal("reply survived failed broadcast", n, err)
	}
	fail(`CREATE TRIGGER interrupt BEFORE DELETE ON grail_jobs_pending WHEN OLD.queue='bots.webhook'
 BEGIN SELECT RAISE(ABORT,'lost write'); END`, jobtest.ExpireLeases)
	for _, want := range []bool{true, false} {
		if ok, err := poll(ctx); ok != want || err != nil {
			t.Fatal(ok, err)
		}
	}
	if n, err := Messages.Count(ctx, records); err != nil || n != 2 || calls.Load() != 2 {
		t.Fatalf("messages=%d requests=%d err=%v", n, calls.Load(), err)
	}
	events, err := (cable.Log{DB: records}).Read(ctx, Topic(room), 0, 10)
	if err != nil || len(events) != 2 || string(events[1].Payload) != "pong" {
		t.Fatal("expected one broadcast reply", len(events), err)
	}
}

// A bot that is busy gets the message again when it asked for it. The room sees nothing of it.
func TestBusyWebhook(t *testing.T) {
	t.Parallel()
	soon := func() string { return time.Now().Add(30 * time.Minute).UTC().Format(http.TimeFormat) }
	for _, tc := range []struct {
		name, after     string
		status, replies int
		old, waits      bool
	}{
		{name: "seconds", status: http.StatusTooManyRequests, after: "30", waits: true, replies: 1},
		{name: "date", status: http.StatusServiceUnavailable, after: soon(), waits: true, replies: 1},
		{name: "too long", status: http.StatusTooManyRequests, after: "7200"},
		{name: "centuries", status: http.StatusTooManyRequests, after: "Fri, 31 Dec 9999 23:59:59 GMT"},
		{name: "no time", status: http.StatusTooManyRequests},
		{name: "old message", status: http.StatusTooManyRequests, after: "30", old: true},
		{name: "other status", status: http.StatusBadRequest, after: "30"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			ctx := t.Context()
			busy := true
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
				if busy {
					w.Header().Set("Retry-After", tc.after)
					w.WriteHeader(tc.status)
					return
				}
				w.Header().Set("Content-Type", "text/plain")
				testcases.WriteString(t, w, "pong")
			}))
			defer server.Close()
			db, room, _ := webhookRoom(t, server.URL)
			records := sqlite.Wrap(db)
			if _, err := (Draft{Body: "ping"}).Publish(ctx, events.Store{DB: records}, room, 1, hookRender); err != nil {
				t.Fatal(err)
			}
			if tc.old {
				if _, err := db.ExecContext(ctx, "UPDATE messages SET created_at=created_at-7200*1000000"); err != nil {
					t.Fatal(err)
				}
			}
			poll, err := Webhooks(records, 1024, hookRender)
			if err != nil {
				t.Fatal(err)
			}
			jobtest.Work(t, poll)
			jobtest.Idle(t, poll) // Waiting or given up, but not at once again.
			busy = false
			if n := jobtest.MakeDue(t, records, hooks); (n == 1) != tc.waits {
				t.Fatalf("%d jobs wait", n)
			}
			if tc.waits {
				jobtest.Work(t, poll)
			}
			if n, err := Messages.Count(ctx, records); err != nil || n != int64(1+tc.replies) {
				t.Fatal(n, err)
			}
		})
	}
}

// A bot that never answers gets one message at a time, and the others don't wait for it.
func TestHangingWebhook(t *testing.T) {
	t.Parallel()
	ctx := t.Context()
	hang := make(chan struct{})
	var asked atomic.Int32
	started := make(chan struct{}, 2)
	slow := httptest.NewServer(http.HandlerFunc(func(http.ResponseWriter, *http.Request) {
		asked.Add(1)
		started <- struct{}{}
		<-hang
	}))
	defer slow.Close()
	answered := make(chan struct{}, 1)
	quick := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		answered <- struct{}{}
		w.WriteHeader(http.StatusNoContent)
	}))
	defer quick.Close()
	db, room, _ := webhookRoom(t, slow.URL)
	records := sqlite.Wrap(db)
	if err := accounts.CreateBot(ctx, records, 1, accounts.BotEdit{Name: new("Clamps"), WebhookURL: quick.URL}); err != nil {
		t.Fatal(err)
	}
	clamps, err := (UserSearch{RoomID: 1, Query: "Clamps"}).Suggestions(ctx, records, 1)
	if err != nil || len(clamps.Users) != 1 {
		t.Fatal("missing bot", err)
	}
	post := func(room int64, body string) {
		if _, failure := (Draft{Body: body}).Publish(ctx, events.Store{DB: records}, room, 1, hookRender); failure != nil {
			t.Fatal(failure)
		}
	}
	post(room, "first")
	post(room, "second")
	post(1, `<action-text-attachment sgid="`+clamps.Users[0].Token+`"></action-text-attachment>`)
	poll, err := Webhooks(records, 1024, hookRender)
	if err != nil {
		t.Fatal(err)
	}
	working, stop := context.WithCancel(ctx)
	done := make(chan error, 1)
	go func() {
		done <- job.Worker{Queues: []job.Poll{poll}, Concurrency: 2, Interval: time.Millisecond}.Run(working)
	}()
	defer func() {
		close(hang)
		stop()
		if failure := <-done; failure != nil {
			t.Error(failure)
		}
	}()
	for _, arrived := range []chan struct{}{started, answered} {
		select {
		case <-arrived:
		case <-time.After(5 * time.Second):
			t.Fatal("a bot waits for the other one")
		}
	}
	if n := asked.Load(); n != 1 {
		t.Fatalf("the slow bot got %d messages at once", n)
	}
}
