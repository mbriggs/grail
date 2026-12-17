package web_test

import (
	"context"
	"crypto/sha256"
	"errors"
	"fmt"
	"sync"
	"testing"
	"time"

	"github.com/mbriggs/grail/actioncable"
	"github.com/mbriggs/grail/examples/once/domain"
	"github.com/mbriggs/grail/examples/once/web"
)

func TestConcurrentMessageDelivery(t *testing.T) {
	db, token, _ := twoReaders(t)
	app, err := web.Routes(db)
	if err != nil {
		t.Fatal(err)
	}
	ctx := t.Context()
	page := signedIn(t, app, token).Get("/rooms/1", 200)
	ident := streamID(signedRoom(t, page.Body.String()))
	subscribe := func(token string) actioncable.Channel {
		t.Helper()
		ch, err := socketFor(t, app, token).Channels["RoomMessagesChannel"](ctx, ident)
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(ch.Close)
		return ch
	}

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

	render := web.RenderCreation()
	renders := 0
	post := func(body string) string {
		t.Helper()
		payload, err := (domain.Draft{Body: body}).Publish(ctx, db, 1, 1, func(p domain.Post) ([]byte, error) {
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
