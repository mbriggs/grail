package web_test

import (
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/mbriggs/grail/actioncable"
	"github.com/mbriggs/grail/cable"
	"github.com/mbriggs/grail/examples/campfire/accounts"
	"github.com/mbriggs/grail/examples/campfire/chat"
	"github.com/mbriggs/grail/examples/campfire/internal/events"
	"github.com/mbriggs/grail/examples/campfire/web"
	"github.com/mbriggs/grail/record/sqlite"
	"github.com/mbriggs/grail/testdb"
)

func roomSubscriber(t testing.TB, app *web.Application, token string) func(string) actioncable.Channel {
	t.Helper()
	page := signedIn(t, app, token).Get("/rooms/1", 200)
	ident := streamID(signedRoom(t, page.Body.String()))
	return func(token string) actioncable.Channel {
		t.Helper()
		ch, err := socketFor(t, app, token).Channels["RoomMessagesChannel"](t.Context(), ident)
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(ch.Close)
		return ch
	}
}

func subscribeReaders(t testing.TB, db *sql.DB, subscribe func(string) actioncable.Channel, count int) map[int]actioncable.Channel {
	t.Helper()
	// Give each socket a different session, even when they share a log read.
	readers := make(map[int]actioncable.Channel)
	for id := 3; id < 3+count; id++ {
		key := fmt.Sprintf("reader-%d", id)
		digest := fmt.Sprintf("%x", sha256.Sum256([]byte(key)))
		if _, err := db.ExecContext(t.Context(), `INSERT INTO users(id,name,email_address,password_digest) VALUES(?1,'Reader',?2,'unused');
 INSERT INTO memberships(room_id,user_id) VALUES(1,?1);
 INSERT INTO sessions(user_id,token_digest,expires_at) VALUES(?1,?3,unixepoch()+3600)`, id, key+"@example.org", digest); err != nil {
			t.Fatal(err)
		}
		readers[id] = subscribe(key)
	}
	return readers
}

// Measure a committed post through the last authorized channel callback.
// Overlapping readers can share log reads. Each still checks its own access.
func BenchmarkMessageDelivery(b *testing.B) {
	for _, kind := range []string{"plain", "mention"} {
		for _, n := range []int{1, 32, 128} {
			b.Run(fmt.Sprintf("%s/%d", kind, n), func(b *testing.B) {
				benchmarkDelivery(b, n, kind == "mention")
			})
		}
	}
}

func benchmarkDelivery(b *testing.B, count int, mention bool) {
	db, token, _ := twoReaders(b)
	pool, queries := testdb.SQLiteQueries(b, db)
	poolRecords := sqlite.Wrap(pool)
	app, err := web.Routes(poolRecords)
	if err != nil {
		b.Fatal(err)
	}
	ctx := b.Context()
	draft := chat.Draft{Body: "broadcast"}
	want := "broadcast"
	if mention {
		page, err := (chat.UserSearch{RoomID: 1}).Suggestions(ctx, sqlite.Wrap(db), 1)
		if err != nil || len(page.Users) == 0 {
			b.Fatalf("mention picker: %v", err)
		}
		user := page.Users[0]
		draft.Body += ` <action-text-attachment sgid="` + user.Token + `"></action-text-attachment>`
		want = fmt.Sprintf(`data-mention="%d"`, user.ID)
	}
	readers := subscribeReaders(b, db, roomSubscriber(b, app, token), count)
	render := web.LoadMessageStreams().Append
	var publication, delivery int64
	queries()
	b.ReportAllocs()
	for b.Loop() {
		payload, err := draft.Publish(ctx, events.Store{DB: poolRecords}, 1, 1, render)
		if err != nil {
			b.Fatal(err)
		}
		expected := string(payload)
		if !strings.Contains(expected, want) {
			b.Fatalf("missing %q", want)
		}
		publication += queries()
		streamCtx, cancel := context.WithTimeout(ctx, 10*time.Second)
		var group sync.WaitGroup
		for id, ch := range readers {
			group.Go(func() { checkDelivery(b, streamCtx, id, ch, expected, errReceived) })
		}
		group.Wait()
		cancel()
		delivery += queries()
	}
	b.ReportMetric(float64(publication)/float64(b.N), "publish-SQL/op")
	b.ReportMetric(float64(delivery)/float64(b.N), "deliver-SQL/op")
}

var errReceived = errors.New("received")

func checkDelivery(t testing.TB, ctx context.Context, id int, ch actioncable.Channel, want any, wantErr error) {
	var got any
	err := ch.Stream(ctx, func(_ context.Context, value any) error {
		got = value
		return errReceived
	})
	if !errors.Is(err, wantErr) || got != want {
		t.Errorf("reader %d received %v, %v, want %v, %v", id, got, err, want, wantErr)
	}
}

func TestConcurrentMessageDelivery(t *testing.T) {
	t.Parallel()
	db, token, _ := twoReaders(t)
	records := sqlite.Wrap(db)
	app, err := web.Routes(records)
	if err != nil {
		t.Fatal(err)
	}
	ctx := t.Context()
	subscribe := roomSubscriber(t, app, token)

	readers := subscribeReaders(t, db, subscribe, 128)

	render := web.LoadMessageStreams().Append
	renders := 0
	post := func(body string) string {
		t.Helper()
		payload, err := (chat.Draft{Body: body}).Publish(ctx, events.Store{DB: records}, 1, 1, func(p chat.Post) ([]byte, error) {
			renders++
			return render(p)
		})
		if err != nil {
			t.Fatal(err)
		}
		return string(payload)
	}
	first := post("before reconnect")
	if _, err := db.ExecContext(t.Context(), `DELETE FROM sessions WHERE user_id>2 AND user_id%2=0;
 DELETE FROM memberships WHERE user_id>2 AND user_id%4=1 AND room_id=1`); err != nil {
		t.Fatal(err)
	}
	fresh := subscribe(token)
	second := post("after reconnect")

	streamCtx, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	var group sync.WaitGroup
	for id, ch := range readers {
		group.Go(func() {
			switch {
			case id%2 == 0:
				checkDelivery(t, streamCtx, id, ch, nil, actioncable.ErrUnauthorized)
			case id%4 == 1:
				checkDelivery(t, streamCtx, id, ch, nil, actioncable.ErrReject)
			default:
				checkDelivery(t, streamCtx, id, ch, first, errReceived)
			}
		})
	}
	checkDelivery(t, streamCtx, 1, fresh, second, errReceived)
	group.Wait()
	if renders != 2 || first == second {
		t.Fatalf("expected two distinct broadcasts, rendered %d times", renders)
	}
}

func TestQueuedMessageEdits(t *testing.T) {
	t.Parallel()
	db, author, peer := twoReaders(t)
	records := sqlite.Wrap(db)
	store := events.Store{DB: records}
	app, err := web.Routes(records)
	if err != nil {
		t.Fatal(err)
	}
	subscribe := roomSubscriber(t, app, author)
	live, revoked := subscribe(author), subscribe(peer)
	ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
	defer cancel()

	// Leave both subscriptions unread until the entire history has committed.
	streams := web.LoadMessageStreams()
	created, err := (chat.Draft{Body: "first draft"}).Publish(ctx, store, 1, 1, streams.Append)
	if err != nil {
		t.Fatal(err)
	}
	ref := chat.MessageRef{Room: 1, ID: 1, Viewer: accounts.Viewer{UserID: 1}}
	edited, err := ref.Update(ctx, store, chat.Draft{Body: "final copy"}, streams.Replace)
	if err != nil {
		t.Fatal(err)
	}
	fresh := subscribe(author)
	reader := signedIn(t, app, author)
	page := reader.Get("/rooms/1", 200).Body.String()
	if strings.Contains(page, "first draft") || !strings.Contains(page, "final copy") {
		t.Fatal("reconnect did not load the edited message")
	}
	removed, err := ref.Destroy(ctx, store, streams.Remove)
	if err != nil {
		t.Fatal(err)
	}
	for target, payload := range map[string][]byte{
		`action="append" target="messages_room_1"`:         created,
		`action="replace" target="presentation_message_1"`: edited,
		`action="remove" target="message_1"`:               removed,
	} {
		if !strings.Contains(string(payload), "<turbo-stream "+target+">") {
			t.Fatalf("expected %s in %s", target, payload)
		}
	}
	reader.Get("/rooms/1/messages/1", 404)

	stop := errors.New("caught up")
	check := func(ch actioncable.Channel, want ...[]byte) {
		t.Helper()
		n := 0
		streamErr := ch.Stream(ctx, func(_ context.Context, value any) error {
			if value != string(want[n]) {
				t.Fatalf("unexpected event at position %d: %v", n, value)
			}
			n++
			if n == len(want) {
				return stop
			}
			return nil
		})
		if !errors.Is(streamErr, stop) {
			t.Fatalf("received %d of %d events: %v", n, len(want), streamErr)
		}
	}
	check(live, created, edited, removed)
	check(fresh, removed)

	// Revoke between sends while the next rendered payload is already queued.
	sent := 0
	err = revoked.Stream(ctx, func(_ context.Context, value any) error {
		sent++
		if sent != 1 || value != string(created) {
			t.Fatalf("unexpected delivery %d: %v", sent, value)
		}
		_, execErr := db.ExecContext(ctx, "DELETE FROM memberships WHERE room_id=1 AND user_id=2")
		return execErr
	})
	if sent != 1 || !errors.Is(err, actioncable.ErrReject) {
		t.Fatalf("sent %d events, stream ended with %v", sent, err)
	}
}

func TestVisitCannotSurviveRejoin(t *testing.T) {
	db, token, _ := twoReaders(t)
	records := sqlite.Wrap(db)
	app, err := web.Routes(records)
	if err != nil {
		t.Fatal(err)
	}
	client := signedIn(t, app, token)
	stream := streamID(signedRoom(t, client.Get("/rooms/1", 200).Body.String()))
	conn := socketFor(t, app, token)
	// Start the clock after setup, which can take seconds on a busy machine.
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()
	subscribe := func(name string, params json.RawMessage) actioncable.Channel {
		t.Helper()
		ch, err := conn.Channels[name](ctx, params)
		if err != nil {
			t.Fatal(err)
		}
		ch.Close = sync.OnceFunc(ch.Close)
		t.Cleanup(ch.Close)
		return ch
	}
	room := json.RawMessage(`{"room_id":1}`)
	old := subscribe("PresenceChannel", room)
	typing := subscribe("TypingNotificationsChannel", room)
	messages := subscribe("RoomMessagesChannel", stream)
	if _, err := db.ExecContext(t.Context(), `DELETE FROM memberships WHERE room_id=1 AND user_id=1;
 INSERT INTO memberships(room_id,user_id) VALUES(1,1)`); err != nil {
		t.Fatal(err)
	}
	fresh := subscribe("PresenceChannel", room)
	writer := subscribe("TypingNotificationsChannel", room)
	for _, action := range []string{"present", "refresh"} {
		if _, err := old.Actions[action](ctx, nil); !errors.Is(err, actioncable.ErrReject) {
			t.Errorf("old %s: %v", action, err)
		}
	}
	if _, err := typing.Actions["start"](ctx, nil); !errors.Is(err, actioncable.ErrReject) {
		t.Errorf("old typist: %v", err)
	}
	old.Close()
	if _, err := fresh.Actions["refresh"](ctx, nil); err != nil {
		t.Fatal(err)
	}
	if _, err := writer.Actions["start"](ctx, nil); err != nil {
		t.Fatal(err)
	}
	if _, err := (cable.Log{DB: records}).Broadcast(ctx, chat.Topic(1), []byte("new message")); err != nil {
		t.Fatal(err)
	}
	for name, ch := range map[string]actioncable.Channel{"typing": typing, "messages": messages} {
		err := ch.Stream(ctx, func(context.Context, any) error { return errors.New("delivered to old subscription") })
		if !errors.Is(err, actioncable.ErrReject) {
			t.Errorf("%s: %v", name, err)
		}
	}
}
