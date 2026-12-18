package web_test

import (
	"context"
	"crypto/sha256"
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
	"github.com/mbriggs/grail/examples/campfire/web"
)

func roomSubscriber(t *testing.T, app *web.Application, token string) func(string) actioncable.Channel {
	t.Helper()
	ctx := t.Context()
	page := signedIn(t, app, token).Get("/rooms/1", 200)
	ident := streamID(signedRoom(t, page.Body.String()))
	return func(token string) actioncable.Channel {
		t.Helper()
		ch, err := socketFor(t, app, token).Channels["RoomMessagesChannel"](ctx, ident)
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(ch.Close)
		return ch
	}
}

func TestConcurrentMessageDelivery(t *testing.T) {
	db, token, _ := twoReaders(t)
	app, err := web.Routes(db)
	if err != nil {
		t.Fatal(err)
	}
	ctx := t.Context()
	subscribe := roomSubscriber(t, app, token)

	// Give each socket a different session, even when they share a log read.
	readers := make(map[int]actioncable.Channel)
	for id := 3; id <= 130; id++ {
		key := fmt.Sprintf("reader-%d", id)
		digest := fmt.Sprintf("%x", sha256.Sum256([]byte(key)))
		if _, err := db.Exec(`INSERT INTO users(id,name,email_address,password_digest) VALUES(?1,'Reader',?2,'unused');
 INSERT INTO memberships(room_id,user_id) VALUES(1,?1);
 INSERT INTO sessions(user_id,token_digest,expires_at) VALUES(?1,?3,unixepoch()+3600)`, id, key+"@example.org", digest); err != nil {
			t.Fatal(err)
		}
		readers[id] = subscribe(key)
	}

	render := web.LoadMessageStreams().Append
	renders := 0
	post := func(body string) string {
		t.Helper()
		payload, err := (chat.Draft{Body: body}).Publish(ctx, db, 1, 1, func(p chat.Post) ([]byte, error) {
			renders++
			return render(p)
		})
		if err != nil {
			t.Fatal(err)
		}
		return string(payload)
	}
	first := post("before reconnect")
	if _, err := db.Exec(`DELETE FROM sessions WHERE user_id>2 AND user_id%2=0;
 DELETE FROM memberships WHERE user_id>2 AND user_id%4=1 AND room_id=1`); err != nil {
		t.Fatal(err)
	}
	fresh := subscribe(token)
	second := post("after reconnect")

	streamCtx, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	stop := errors.New("received")
	check := func(id int, ch actioncable.Channel, want any, wantErr error) {
		var got any
		err := ch.Stream(streamCtx, func(_ context.Context, value any) error {
			got = value
			return stop
		})
		if !errors.Is(err, wantErr) || got != want {
			t.Errorf("reader %d received %v, %v, want %v, %v", id, got, err, want, wantErr)
		}
	}
	var group sync.WaitGroup
	for id, ch := range readers {
		group.Go(func() {
			switch {
			case id%2 == 0:
				check(id, ch, nil, actioncable.ErrUnauthorized)
			case id%4 == 1:
				check(id, ch, nil, actioncable.ErrReject)
			default:
				check(id, ch, first, stop)
			}
		})
	}
	check(1, fresh, second, stop)
	group.Wait()
	if renders != 2 || first == second {
		t.Fatalf("expected two distinct broadcasts, rendered %d times", renders)
	}
}

func TestQueuedMessageEdits(t *testing.T) {
	db, author, peer := twoReaders(t)
	app, err := web.Routes(db)
	if err != nil {
		t.Fatal(err)
	}
	subscribe := roomSubscriber(t, app, author)
	live, revoked := subscribe(author), subscribe(peer)
	ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
	defer cancel()

	// Leave both subscriptions unread until the entire history has committed.
	streams := web.LoadMessageStreams()
	created, err := (chat.Draft{Body: "first draft"}).Publish(ctx, db, 1, 1, streams.Append)
	if err != nil {
		t.Fatal(err)
	}
	ref := chat.MessageRef{Room: 1, ID: 1, Viewer: accounts.Viewer{UserID: 1}}
	edited, err := ref.Update(ctx, db, chat.Draft{Body: "final copy"}, streams.Replace)
	if err != nil {
		t.Fatal(err)
	}
	fresh := subscribe(author)
	reader := signedIn(t, app, author)
	page := reader.Get("/rooms/1", 200).Body.String()
	if strings.Contains(page, "first draft") || !strings.Contains(page, "final copy") {
		t.Fatal("reconnect did not load the edited message")
	}
	removed, err := ref.Destroy(ctx, db, streams.Remove)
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
		err := ch.Stream(ctx, func(_ context.Context, value any) error {
			if value != string(want[n]) {
				t.Fatalf("unexpected event at position %d: %v", n, value)
			}
			n++
			if n == len(want) {
				return stop
			}
			return nil
		})
		if !errors.Is(err, stop) {
			t.Fatalf("received %d of %d events: %v", n, len(want), err)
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
		_, err := db.ExecContext(ctx, "DELETE FROM memberships WHERE room_id=1 AND user_id=2")
		return err
	})
	if sent != 1 || !errors.Is(err, actioncable.ErrReject) {
		t.Fatalf("sent %d events, stream ended with %v", sent, err)
	}
}

func TestVisitCannotSurviveRejoin(t *testing.T) {
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()
	db, token, _ := twoReaders(t)
	app, err := web.Routes(db)
	if err != nil {
		t.Fatal(err)
	}
	client := signedIn(t, app, token)
	stream := streamID(signedRoom(t, client.Get("/rooms/1", 200).Body.String()))
	conn := socketFor(t, app, token)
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
	if _, err := db.Exec(`DELETE FROM memberships WHERE room_id=1 AND user_id=1;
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
	if _, err := (cable.SQLite{DB: db}).Broadcast(ctx, chat.Topic(1), []byte("new message")); err != nil {
		t.Fatal(err)
	}
	for name, ch := range map[string]actioncable.Channel{"typing": typing, "messages": messages} {
		err := ch.Stream(ctx, func(context.Context, any) error { return errors.New("delivered to old subscription") })
		if !errors.Is(err, actioncable.ErrReject) {
			t.Errorf("%s: %v", name, err)
		}
	}
}
