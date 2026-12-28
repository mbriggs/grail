package chat

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/netip"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/mbriggs/grail/examples/campfire/accounts"
	"github.com/mbriggs/grail/examples/campfire/internal/events"
	"github.com/mbriggs/grail/internal/testcases"
	"github.com/mbriggs/grail/job"
	"github.com/mbriggs/grail/job/jobtest"
	"github.com/mbriggs/grail/record/sqlite"
	"github.com/mbriggs/grail/report"
	"github.com/mbriggs/grail/testdb"
	"github.com/mbriggs/grail/webpush"
)

func TestRoomPush(t *testing.T) {
	t.Parallel()
	ctx := t.Context()
	db, token := presenceDB(t)
	records := sqlite.Wrap(db)
	store := events.Store{DB: records}
	db.SetMaxOpenConns(1)
	exec := func(q string, args ...any) {
		t.Helper()
		if _, err := db.ExecContext(t.Context(), q, args...); err != nil {
			t.Fatal(err)
		}
	}
	exec(`INSERT INTO push_subscriptions(user_id,endpoint,p256dh_key,auth_key,user_agent,created_at,updated_at)
 VALUES(1,'one','key','auth','agent',1,1),(1,'two','key','auth','agent',1,1),(2,'author','key','auth','agent',1,1);
 UPDATE memberships SET involvement='everything' WHERE user_id=2`)
	var mu sync.Mutex
	var sent []notification
	poll, registerErr := PushMessages(records, func(ctx context.Context, s accounts.PushSubscription, p []byte) error {
		mu.Lock()
		defer mu.Unlock()
		if s.UserID != 1 {
			t.Error("sent to author")
		}
		var n notification
		if err := json.Unmarshal(p, &n); err != nil {
			t.Error(err)
		}
		sent = append(sent, n)
		return nil
	})
	if registerErr != nil {
		t.Fatal(registerErr)
	}
	drain := func(work bool, want int) {
		t.Helper()
		sent = nil
		if ok, err := poll(ctx); ok != work || err != nil || len(sent) != want {
			t.Fatalf("processed=%v sent=%d want %d err=%v", ok, len(sent), want, err)
		}
		if want == 0 {
			return
		}
		latest, err := Messages.Last(ctx, records)
		if err != nil {
			t.Fatal(err)
		}
		for _, n := range sent {
			data := n.Options.Data
			if data.Room != latest.RoomID || data.At != float64(latest.CreatedAt)/1e6 {
				t.Fatalf("dismissal data %+v, want room %d at %d µs", data, latest.RoomID, latest.CreatedAt)
			}
		}
	}
	render := func(Post) ([]byte, error) { return []byte("post"), nil }
	post := func(room int64, text string) {
		t.Helper()
		if _, err := (Draft{Body: text}).Publish(ctx, store, room, 2, render); err != nil {
			t.Fatal(err)
		}
	}
	fail := errors.New("render failed")
	if _, err := (Draft{Body: "rollback"}).Publish(ctx, store, 1, 2, func(Post) ([]byte, error) { return nil, fail }); !errors.Is(err, fail) {
		t.Fatal(err)
	}
	drain(false, 0)
	list, err := (UserSearch{RoomID: 1, Query: "Ada"}).Suggestions(ctx, records, 2)
	if err != nil || len(list.Users) != 1 {
		t.Fatal(err)
	}
	mention := `<action-text-attachment sgid="` + list.Users[0].Token + `"></action-text-attachment>`
	post(1, "Hi @Ada")
	latest, err := Messages.Last(ctx, records)
	if err != nil {
		t.Fatal(err)
	}
	batch, err := (pushJob{Message: latest.ID}).notifications(ctx, records, pushCursor{})
	if err != nil || len(batch.devices) != 0 || batch.notice != (notification{}) {
		t.Errorf("built payload without recipients: %+v, %v", batch, err)
	}
	drain(true, 0)
	post(1, "Hi "+mention)
	drain(true, 2)
	n := sent[0]
	if n.Title == "" || n.Options.Body != "Grace: Hi @Ada" || n.Options.Data.Path != "/rooms/1" || n.Options.Data.Room != 1 || n.Options.Data.At == 0 || n.Options.Data.Badge != 1 || n.Options.Icon != "/account/logo" {
		t.Fatalf("payload %+v", n)
	}
	for _, level := range []string{"nothing", "invisible", "everything"} {
		post(1, "Hi "+mention)
		exec("UPDATE memberships SET involvement=? WHERE user_id=1", level)
		if level == "everything" {
			drain(true, 2)
		} else {
			drain(true, 0)
		}
	}
	for _, tc := range []struct{ caption, want string }{{"", "Grace: report.txt"}, {"<b>Report</b>", "Grace: Report"}} {
		draft := Draft{Body: tc.caption, File: upload("report.txt", []byte("confidential"))}
		if _, publishErr := draft.Publish(ctx, store, 1, 2, render); publishErr != nil {
			t.Fatal(publishErr)
		}
		drain(true, 2)
		if got := sent[0].Options.Body; got != tc.want {
			t.Fatal(got)
		}
	}
	post(1, "read")
	visit, err := Enter(ctx, store, token, 1)
	if err != nil {
		t.Fatal(err)
	}
	drain(true, 0)
	if absentErr := visit.Absent(ctx, records); absentErr != nil {
		t.Fatal(absentErr)
	}
	post(1, "back")
	drain(true, 2)
	post(1, "ban")
	exec("UPDATE users SET status='banned' WHERE id=1")
	drain(true, 0)
	exec("UPDATE users SET status='active' WHERE id=1")
	pair, err := (RoomChange{Type: Direct, Users: []int64{2}}).Save(ctx, store, 1, 0)
	if err != nil {
		t.Fatal(err)
	}
	post(pair.ID, "private")
	exec("UPDATE users SET status='banned' WHERE id=1")
	drain(true, 0)
	exec("UPDATE users SET status='active' WHERE id=1")
	post(1, strings.Repeat("茶", 4200))
	drain(true, 2)
	if sent[0].Options.Body != "Grace: "+strings.Repeat("茶", 199)+"…" {
		t.Fatal(sent[0].Options.Body)
	}
	post(pair.ID, strings.Repeat("茶", 201))
	drain(true, 2)
	n = sent[0]
	if n.Title != "Grace" || n.Options.Body != strings.Repeat("茶", 199)+"…" || n.Options.Data.Badge != 2 {
		t.Fatalf("direct %+v", n)
	}
	post(1, "removed "+mention)
	exec("DELETE FROM memberships WHERE room_id=1 AND user_id=1")
	drain(true, 0)
	post(pair.ID, "retracted")
	exec("DELETE FROM messages WHERE body='retracted'")
	drain(true, 0)
	drain(false, 0)
}

func TestDeviceExpiry(t *testing.T) {
	t.Parallel()
	ctx := t.Context()
	db, token := presenceDB(t)
	records := sqlite.Wrap(db)
	db.SetMaxOpenConns(1)
	s := accounts.PushSubscription{Endpoint: "https://web.push.apple.com/one", P256dhKey: "key", AuthKey: "auth"}
	check := func(err error) {
		t.Helper()
		if err != nil {
			t.Fatal(err)
		}
	}
	publicAnswer := func(context.Context, string, string) ([]netip.Addr, error) {
		return []netip.Addr{netip.MustParseAddr("8.8.8.8")}, nil
	}
	check(s.Register(ctx, records, token, publicAnswer))
	_, err := db.ExecContext(t.Context(), "UPDATE push_subscriptions SET updated_at=1")
	check(err)
	var attempts atomic.Int32
	poll, registerErr := PushMessages(records, func(ctx context.Context, device accounts.PushSubscription, p []byte) error {
		var n notification
		if decodeErr := json.Unmarshal(p, &n); decodeErr != nil || n.Title != "Campfire Test" || n.Options.Body == "" || n.Options.Data.Path != "/users/me/push_subscriptions" || device.ID != 1 {
			t.Error("test payload", n, decodeErr)
		}
		if attempts.Add(1) == 1 {
			// The same device can resync while its old delivery is in flight.
			if registerErr := s.Register(ctx, records, token, publicAnswer); registerErr != nil {
				t.Error(registerErr)
			}
		}
		return webpush.ErrExpired
	})
	if registerErr != nil {
		t.Fatal(registerErr)
	}
	// A queued test must observe the same account suspension as a room post.
	check(TestNotification(ctx, records, 1, 1))
	_, err = db.ExecContext(t.Context(), "UPDATE users SET status='banned' WHERE id=1")
	check(err)
	if ok, pollErr := poll(ctx); !ok || pollErr != nil || attempts.Load() != 0 {
		t.Fatal("test sent after ban", ok, pollErr, attempts.Load())
	}
	_, err = db.ExecContext(t.Context(), "UPDATE users SET status='active' WHERE id=1")
	check(err)
	for _, keep := range []bool{true, false} {
		check(TestNotification(ctx, records, 1, 1))
		if ok, err := poll(ctx); !ok || err != nil {
			t.Fatal(ok, err)
		}
		if any, err := accounts.PushSubscriptions.Exists(ctx, records); err != nil || any != keep {
			t.Fatal("stale device deletion", any, err)
		}
	}
	if attempts.Load() != 2 {
		t.Fatal(attempts.Load())
	}
}

func TestPushBadgeBatch(t *testing.T) {
	t.Parallel()
	pool, _ := presenceDB(t)
	db, takeCount := testdb.SQLiteQueries(t, pool)
	if _, err := pool.ExecContext(t.Context(), "UPDATE memberships SET involvement='everything',unread_at=CASE WHEN user_id=1 THEN 1 END WHERE room_id=1"); err != nil {
		t.Fatal(err)
	}
	for i := 1; i <= 4; i++ {
		if _, err := pool.ExecContext(t.Context(), `INSERT INTO push_subscriptions(user_id,endpoint,p256dh_key,auth_key,user_agent,created_at,updated_at)
 VALUES(?,?,'key','auth','agent',1,1)`, 1+i%2, fmt.Sprint(i)); err != nil {
			t.Fatal(err)
		}
		if i%2 != 0 {
			continue
		}
		devices, err := (Message{RoomID: 1}).destinations(t.Context(), sqlite.Wrap(db), pushCursor{}, nil)
		if count := takeCount(); err != nil || len(devices) != i || count != 1 {
			t.Fatalf("%d devices in %d queries: %v", len(devices), count, err)
		}
		for _, d := range devices {
			if d.Badge != int(2-d.UserID) {
				t.Fatalf("user %d received badge %d", d.UserID, d.Badge)
			}
		}
	}
}

// Posting uses one batch of directory refreshes even when Cable switches
// from bound values to packed input. Push reads access again for each page.
func TestMessageFanout(t *testing.T) {
	t.Parallel()
	small := checkFanout(t, 1)
	large := checkFanout(t, 1025)
	if small != large {
		t.Fatalf("publishing grew from %d to %d database calls", small, large)
	}
	t.Logf("publishing to 1 and 1025 recipients used %d calls each", small)
}

func checkFanout(t *testing.T, recipients int) int64 {
	t.Helper()
	ctx := t.Context()
	db, _ := presenceDB(t)
	if _, err := db.ExecContext(ctx, `WITH RECURSIVE people(id) AS (
 SELECT 3 WHERE ?1>=3 UNION ALL SELECT id+1 FROM people WHERE id<?1
 ) INSERT INTO users(id,name,password_digest) SELECT id,'Member','x' FROM people`, recipients+1); err != nil {
		t.Fatal(err)
	}
	if _, err := db.ExecContext(ctx, `INSERT INTO memberships(room_id,user_id) SELECT 1,id FROM users WHERE id>2;
 UPDATE memberships SET involvement='everything';
 INSERT INTO push_subscriptions(id,user_id,endpoint,p256dh_key,auth_key,user_agent,created_at,updated_at)
 SELECT id,id,'device-'||id,'key','auth','agent',1,1 FROM users`); err != nil {
		t.Fatal(err)
	}
	pool, takeCount := testdb.SQLiteQueries(t, db)
	takeCount()
	if _, err := (Draft{Body: "Hello"}).Publish(ctx, events.Store{DB: sqlite.Wrap(pool)}, 1, 1, func(Post) ([]byte, error) { return []byte("post"), nil }); err != nil {
		t.Fatal(err)
	}
	calls := takeCount()
	var refreshed int
	if err := db.QueryRowContext(ctx, `SELECT count(DISTINCT m.user_id) FROM memberships m JOIN grail_cable_messages c
 ON c.topic='user:'||m.user_id||':rooms' WHERE m.unread_at IS NOT NULL AND m.user_id<>1 AND CAST(c.payload AS TEXT)='refresh'`).Scan(&refreshed); err != nil || refreshed != recipients {
		t.Fatalf("%d of %d unread directories refreshed, err=%v", refreshed, recipients, err)
	}
	checkFanoutDelivery(t, pool, recipients)
	t.Logf("%d recipients: %d worker statements", recipients, takeCount())
	return calls
}

func checkFanoutDelivery(t *testing.T, db *sql.DB, recipients int) {
	t.Helper()
	var mu sync.Mutex
	seen := make(map[int64]bool)
	last := int64(recipients + 1)
	revoke := recipients > pushConcurrency
	poll, registerErr := PushMessages(sqlite.Wrap(db), func(ctx context.Context, s accounts.PushSubscription, _ []byte) error {
		mu.Lock()
		defer mu.Unlock()
		if len(seen) == 0 && revoke {
			if _, err := db.ExecContext(ctx, "DELETE FROM memberships WHERE room_id=1 AND user_id=?", last); err != nil {
				t.Error(err)
			}
		}
		if seen[s.UserID] || s.UserID == 1 || (revoke && s.UserID == last) {
			t.Errorf("unexpected push to user %d", s.UserID)
		}
		seen[s.UserID] = true
		return nil
	})
	if registerErr != nil {
		t.Fatal(registerErr)
	}
	if revoke {
		recipients--
	}
	if ok, err := poll(t.Context()); err != nil || !ok || len(seen) != recipients {
		t.Fatalf("delivered to %d of %d recipients, processed=%v err=%v", len(seen), recipients, ok, err)
	}
	if ok, err := poll(t.Context()); err != nil || ok {
		t.Fatalf("extra push job, processed=%v err=%v", ok, err)
	}
}

func TestPushRevocation(t *testing.T) {
	t.Parallel()
	ctx := t.Context()
	db, _ := presenceDB(t)
	records := sqlite.Wrap(db)
	plan := testdb.SQLiteReadPlan(t, db, func(reader sqlite.DB) error {
		_, err := roomDevices(t.Context(), sqlite.Wrap(reader), 1, 1, 11, 2, []string{"1"}, 1, 1, pushConcurrency)
		return err
	})
	if !strings.Contains(plan, "room_id=? AND user_id>?") || strings.Contains(plan, "TEMP B-TREE FOR ORDER BY") {
		t.Fatalf("expected a membership range without a room-wide sort:\n%s", plan)
	}
	if _, err := db.ExecContext(t.Context(), `INSERT INTO users(name,password_digest) VALUES('Jo','x');
 INSERT INTO memberships(room_id,user_id,involvement) VALUES(1,3,'everything');
 UPDATE memberships SET involvement='mentions' WHERE user_id=1;
 WITH RECURSIVE devices(id) AS (VALUES(1) UNION ALL SELECT id+1 FROM devices WHERE id<12)
 INSERT INTO push_subscriptions(id,user_id,endpoint,p256dh_key,auth_key,user_agent,created_at,updated_at)
 SELECT id,CASE WHEN id=1 THEN 3 ELSE 1 END,'device-'||id,'key','auth','agent',1,1 FROM devices`); err != nil {
		t.Fatal(err)
	}
	list, err := (UserSearch{RoomID: 1, Query: "Ada"}).Suggestions(ctx, records, 2)
	if err != nil || len(list.Users) != 1 {
		t.Fatal(err)
	}
	tag := `<action-text-attachment sgid="` + list.Users[0].Token + `"></action-text-attachment>`
	if _, err := (Draft{Body: tag + " and " + tag}).Publish(ctx, events.Store{DB: records}, 1, 2, func(Post) ([]byte, error) { return []byte("post"), nil }); err != nil {
		t.Fatal(err)
	}

	// Remove Ada before any of the first ten deliveries can finish.
	// Device 12 loses access. Jo registered first, but follows Ada in room order.
	var remove sync.Once
	var mu sync.Mutex
	seen := make(map[int64]string)
	poll, registerErr := PushMessages(records, func(ctx context.Context, s accounts.PushSubscription, payload []byte) error {
		remove.Do(func() {
			if _, err := db.ExecContext(ctx, "DELETE FROM memberships WHERE room_id=1 AND user_id=1"); err != nil {
				t.Error(err)
			}
		})
		var n notification
		if err := json.Unmarshal(payload, &n); err != nil {
			t.Error(err)
		}
		mu.Lock()
		defer mu.Unlock()
		if _, duplicate := seen[s.ID]; duplicate {
			t.Errorf("duplicate push to device %d", s.ID)
		}
		seen[s.ID] = n.Options.Body
		return nil
	})
	if registerErr != nil {
		t.Fatal(registerErr)
	}
	if ok, err := poll(ctx); !ok || err != nil {
		t.Fatalf("processed=%v err=%v", ok, err)
	}
	for id := int64(2); id <= 11; id++ {
		if seen[id] != "Grace: @Ada and @Ada" {
			t.Errorf("device %d got %q", id, seen[id])
		}
	}
	if len(seen) != 11 || seen[1] != "Grace: @someone and @someone" {
		t.Fatalf("after removal: device 12 got %q, device 1 got %q", seen[12], seen[1])
	}
}

func TestPushWorkerShutdown(t *testing.T) {
	t.Parallel()
	ctx := t.Context()
	db, _ := presenceDB(t)
	records := sqlite.Wrap(db)
	if _, err := db.ExecContext(t.Context(), `INSERT INTO push_subscriptions(user_id,endpoint,p256dh_key,auth_key,user_agent,created_at,updated_at)
 VALUES(1,'device','key','auth','agent',1,1)`); err != nil {
		t.Fatal(err)
	}
	if err := TestNotification(ctx, records, 1, 1); err != nil {
		t.Fatal(err)
	}

	// Stop after the last device starts. Exceeding the worker grace period
	// must release the claim even when there is no next batch to read.
	parent, stop := context.WithTimeout(ctx, 10*time.Second)
	defer stop()
	started := false
	interrupted, registerErr := PushMessages(records, func(work context.Context, _ accounts.PushSubscription, _ []byte) error {
		started = true
		stop()
		<-work.Done()
		// Resolution redacts its underlying error, including cancellation.
		return accounts.ErrPushEndpoint
	})
	if registerErr != nil {
		t.Fatal(registerErr)
	}
	worker := job.Worker{Queues: []job.Poll{interrupted}, Grace: time.Millisecond, OnError: func(err error) {
		if !errors.Is(err, context.Canceled) {
			t.Error(err)
		}
	}}
	if err := worker.Run(parent); err != nil {
		t.Fatal(err)
	}
	if !started {
		t.Fatal("worker never attempted delivery")
	}
	var attempts int
	if err := db.QueryRowContext(t.Context(), "SELECT attempts FROM grail_jobs_pending WHERE queue='rooms.push' AND token IS NULL").Scan(&attempts); err != nil || attempts != 0 {
		t.Fatalf("interrupted job was not released: attempts=%d, err=%v", attempts, err)
	}

	// A provider deadline while the worker is healthy is a device failure.
	// Retrying that failure would also replay successful devices.
	calls := 0
	restarted, registerErr := PushMessages(records, func(context.Context, accounts.PushSubscription, []byte) error {
		calls++
		return context.DeadlineExceeded
	})
	if registerErr != nil {
		t.Fatal(registerErr)
	}
	for _, want := range []bool{true, false} {
		if ok, err := restarted(ctx); ok != want || err != nil || calls != 1 {
			t.Fatalf("after restart: worked=%v, deliveries=%d, err=%v", ok, calls, err)
		}
	}
}

func TestPushDeviceFailures(t *testing.T) {
	t.Parallel()
	for _, mode := range []string{"same error", "panic", "expired"} {
		t.Run(mode, func(t *testing.T) {
			db, _ := presenceDB(t)
			records := sqlite.Wrap(db)
			if _, err := db.ExecContext(t.Context(), `UPDATE memberships SET involvement='everything';
INSERT INTO push_subscriptions(user_id,endpoint,p256dh_key,auth_key,user_agent,created_at,updated_at)
VALUES(1,'one','key','auth','agent',1,1),(1,'two','key','auth','agent',1,1),(1,'ok','key','auth','agent',1,1)`); err != nil {
				t.Fatal(err)
			}
			var failures, successful atomic.Int32
			ctx := report.WithSubscriber(t.Context(), "push", func(_ context.Context, event report.Event) {
				if event.Source != "campfire.push" || !event.Handled || strings.Contains(event.Err.Error(), "private-device") {
					t.Error("invalid push report", event.Source, event.Handled)
				}
				failures.Add(1)
			})
			if _, err := (Draft{Body: "hello"}).Publish(ctx, events.Store{DB: records}, 1, 2, func(Post) ([]byte, error) { return []byte("post"), nil }); err != nil {
				t.Fatal(err)
			}
			poll, registerErr := PushMessages(records, func(_ context.Context, s accounts.PushSubscription, _ []byte) error {
				if s.Endpoint == "ok" {
					successful.Add(1)
					return nil
				}
				switch mode {
				case "panic":
					panic("private-device")
				case "expired":
					return webpush.ErrExpired
				}
				return accounts.ErrPushEndpoint
			})
			if registerErr != nil {
				t.Fatal(registerErr)
			}
			for _, want := range []bool{true, false} {
				if ok, err := poll(ctx); ok != want || err != nil {
					t.Fatal(ok, err)
				}
			}
			if successful.Load() != 1 {
				t.Fatalf("successful deliveries %d", successful.Load())
			}
			devices, err := accounts.Devices(1).All(ctx, records)
			if err != nil {
				t.Fatal(err)
			}
			if mode == "expired" {
				if failures.Load() != 0 || len(devices) != 1 || devices[0].Endpoint != "ok" {
					t.Fatalf("after expiry got %d reports and %d devices, want only the working device", failures.Load(), len(devices))
				}
			} else if failures.Load() != 2 || len(devices) != 3 {
				t.Fatalf("got %d reports and %d devices, want two reports and all three devices", failures.Load(), len(devices))
			}
		})
	}
}

func TestPushPayloadSize(t *testing.T) {
	t.Parallel()
	ctx := t.Context()
	db, _ := presenceDB(t)
	records := sqlite.Wrap(db)
	store := events.Store{DB: records}
	pair, err := (RoomChange{Type: Direct, Users: []int64{2}}).Save(ctx, store, 1, 0)
	if err != nil {
		t.Fatal(err)
	}
	if _, execErr := db.ExecContext(t.Context(), `INSERT INTO push_subscriptions(user_id,endpoint,p256dh_key,auth_key,user_agent,created_at,updated_at)
 VALUES(1,'device','key','auth','agent',1,1);
 UPDATE memberships SET involvement='everything' WHERE user_id=1`); execErr != nil {
		t.Fatal(execErr)
	}
	public, private, err := webpush.GenerateKey()
	if err != nil {
		t.Fatal(err)
	}
	sender, err := webpush.New(private, "mailto:ops@example.org")
	if err != nil {
		t.Fatal(err)
	}
	services := accounts.PushProviders(func(context.Context, string, string) ([]netip.Addr, error) {
		return []netip.Addr{netip.MustParseAddr("8.8.8.8")}, nil
	})
	services.Transport = func(req *http.Request, _ netip.Addr) error {
		defer testcases.Close(t, req.Body)
		if req.ContentLength > 4096 || req.ContentLength < 103 {
			t.Errorf("invalid push record size: %d", req.ContentLength)
		}
		return nil
	}
	var got notification
	poll, registerErr := PushMessages(records, func(ctx context.Context, _ accounts.PushSubscription, payload []byte) error {
		err := sender.Send(ctx, services, webpush.Notification{
			Endpoint: "https://web.push.apple.com/one", P256dh: public, Auth: "AAAAAAAAAAAAAAAAAAAAAA", Payload: payload,
		})
		if err != nil {
			t.Errorf("cannot encrypt %d bytes: %v", len(payload), err)
		}
		if err := json.Unmarshal(payload, &got); err != nil {
			t.Error(err)
		}
		return nil
	})
	if registerErr != nil {
		t.Fatal(registerErr)
	}
	check := func(room int64, body, title, want string) {
		t.Helper()
		got = notification{}
		if _, err := (Draft{Body: body}).Publish(ctx, store, room, 2, func(Post) ([]byte, error) { return []byte("post"), nil }); err != nil {
			t.Fatal(err)
		}
		if ok, err := poll(ctx); !ok || err != nil {
			t.Fatal(ok, err)
		}
		if got.Title != title || got.Options.Body != want || got.Options.Data.Room != room {
			t.Errorf("wrong notification for room %d: title %d bytes, body %d bytes", room, len(got.Title), len(got.Options.Body))
		}
	}
	if _, err := db.ExecContext(t.Context(), "UPDATE users SET name=? WHERE id=2", strings.Repeat("茶", 1500)); err != nil {
		t.Fatal(err)
	}
	check(pair.ID, "hi", strings.Repeat("茶", 199)+"…", "hi")
	// Each ampersand expands to six bytes in the JSON sent for encryption.
	if _, err := db.ExecContext(t.Context(), "UPDATE rooms SET name=? WHERE id=1", strings.Repeat("&", 201)); err != nil {
		t.Fatal(err)
	}
	if _, err := db.ExecContext(t.Context(), "UPDATE users SET name=? WHERE id=2", strings.Repeat("&", 201)); err != nil {
		t.Fatal(err)
	}
	short := strings.Repeat("&", 199) + "…"
	check(1, strings.Repeat("&amp;", 201), short, short+": "+short)
}

// Rails Campfire's WebPush::Pool invalidates expired subscriptions only.
// See testdata/grail_push_test.rb for the provider-side comparison.
func TestPushProviderResponses(t *testing.T) {
	t.Parallel()
	db, _ := presenceDB(t)
	records := sqlite.Wrap(db)
	if _, err := db.ExecContext(t.Context(), `INSERT INTO push_subscriptions(user_id,endpoint,p256dh_key,auth_key,user_agent,created_at,updated_at)
VALUES(1,'device','key','auth','agent',1,1)`); err != nil {
		t.Fatal(err)
	}
	for _, result := range []error{webpush.StatusError(404), webpush.StatusError(429), webpush.ErrExpired} {
		var reports []error
		ctx := report.WithSubscriber(t.Context(), "provider", func(_ context.Context, e report.Event) {
			reports = append(reports, e.Err)
		})
		if err := TestNotification(ctx, records, 1, 1); err != nil {
			t.Fatal(err)
		}
		poll, registerErr := PushMessages(records, func(context.Context, accounts.PushSubscription, []byte) error { return result })
		if registerErr != nil {
			t.Fatal(registerErr)
		}
		if worked, err := poll(ctx); !worked || err != nil {
			t.Fatal(result, worked, err)
		}
		keep := !errors.Is(result, webpush.ErrExpired)
		if exists, err := accounts.PushSubscriptions.Exists(ctx, records); err != nil || exists != keep {
			t.Fatal(result, exists, err)
		}
		if keep && (len(reports) != 1 || !errors.Is(reports[0], result)) || !keep && len(reports) != 0 {
			t.Fatal(result, reports)
		}
	}
}

// The workers were away for longer than anyone cares about a push.
func TestLatePushIsDropped(t *testing.T) {
	t.Parallel()
	db, _ := presenceDB(t)
	records := sqlite.Wrap(db)
	if _, err := db.ExecContext(t.Context(), `UPDATE memberships SET involvement='everything';
INSERT INTO push_subscriptions(user_id,endpoint,p256dh_key,auth_key,user_agent,created_at,updated_at)
VALUES(1,'phone','key','auth','agent',1,1)`); err != nil {
		t.Fatal(err)
	}
	sent := 0
	poll, err := PushMessages(records, func(context.Context, accounts.PushSubscription, []byte) error { sent++; return nil })
	if err != nil {
		t.Fatal(err)
	}
	for _, late := range []bool{false, true} {
		if _, err := (Draft{Body: "hello"}).Publish(t.Context(), events.Store{DB: records}, 1, 2, func(Post) ([]byte, error) { return []byte("post"), nil }); err != nil {
			t.Fatal(err)
		}
		if late {
			if n := jobtest.MissStart(t, records, pushes); n != 1 {
				t.Fatalf("%d pushes with a limit", n)
			}
		}
		if worked, err := poll(t.Context()); !worked || err != nil {
			t.Fatal(worked, err)
		}
		jobtest.Idle(t, poll)
	}
	if sent != 1 {
		t.Fatalf("sent %d pushes", sent)
	}
}
