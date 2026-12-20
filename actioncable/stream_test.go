package actioncable_test

import (
	"context"
	"encoding/json"
	"errors"
	"slices"
	"testing"
	"time"

	"github.com/mbriggs/grail/actioncable"
	"github.com/mbriggs/grail/cable"
	"github.com/mbriggs/grail/internal/testdb"
)

func TestStreamFrom(t *testing.T) {
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()
	log := sqliteLog(t)
	listener := cable.Stream{Source: log}.Shared()
	invalid, err := listener.Subscribe(ctx, "room")
	if err != nil {
		t.Fatal(err)
	}
	if _, streamFromErr := actioncable.StreamFrom(invalid, nil); streamFromErr == nil {
		t.Fatal("missing delivery policy")
	}
	post := func(text string) {
		t.Helper()
		if _, broadcastErr := log.Broadcast(ctx, "room", []byte(text)); broadcastErr != nil {
			t.Fatal(broadcastErr)
		}
	}
	post("before")
	sub, err := listener.Subscribe(ctx, "room")
	if err != nil {
		t.Fatal(err)
	}
	ch, err := actioncable.StreamFrom(sub, func(ctx context.Context, event cable.Message) (any, error) {
		switch string(event.Payload) {
		case "hidden":
			return nil, nil
		case "revoked":
			return nil, actioncable.ErrReject
		default:
			return "visible: " + string(event.Payload), nil
		}
	})
	if err != nil {
		t.Fatal(err)
	}
	defer ch.Close()
	// Published after subscription but before the server starts the producer.
	for _, v := range []string{"one", "hidden", "two", "revoked", "late"} {
		post(v)
	}
	var got []string
	err = ch.Stream(ctx, func(ctx context.Context, value any) error {
		got = append(got, value.(string))
		return nil
	})
	if !errors.Is(err, actioncable.ErrReject) || !slices.Equal(got, []string{"visible: one", "visible: two"}) {
		t.Fatalf("deliveries %q, error %v", got, err)
	}
}

func TestForwardPostgres(t *testing.T) {
	exerciseForward(t, cable.Postgres{DB: testdb.Postgres(t, cable.Migrations())})
}

func TestForward(t *testing.T) {
	exerciseForward(t, sqliteLog(t))
}

func TestSubscribeTo(t *testing.T) {
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()
	log := sqliteLog(t)
	listener := cable.Stream{Source: log}.Shared()
	checks := 0
	subscribe := actioncable.SubscribeTo[json.RawMessage](listener, "sales", func(context.Context) error {
		checks++
		return nil
	})
	open := func() actioncable.Channel {
		t.Helper()
		ch, err := subscribe(ctx, json.RawMessage(`{"channel":"Stock","topic":"other"}`))
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(ch.Close)
		return ch
	}
	post := func(topic, value string) {
		t.Helper()
		if _, err := log.Broadcast(ctx, topic, []byte(value)); err != nil {
			t.Fatal(err)
		}
	}
	post("sales", "0")
	early := open()
	post("other", "99")
	post("sales", "1")
	late := open()
	post("sales", "2")
	first := func(ch actioncable.Channel, want string) {
		t.Helper()
		stop := errors.New("first delivery")
		err := ch.Stream(ctx, func(_ context.Context, data any) error {
			if got, ok := data.(json.RawMessage); !ok || string(got) != want {
				t.Fatalf("received %T %v, want raw JSON %s", data, data, want)
			}
			return stop
		})
		if !errors.Is(err, stop) {
			t.Fatal(err)
		}
	}
	first(early, "1")
	first(late, "2")
	if checks != 4 {
		t.Fatalf("got %d checks, want one per subscription and delivery", checks)
	}
}

func exerciseForward(t *testing.T, log retainedLog) {
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()
	listener := cable.Stream{Source: log, BatchSize: 8}.Shared()
	if _, err := actioncable.Forward[string](ctx, listener, "room", nil); err == nil {
		t.Fatal("accepted missing authorization")
	}
	denied := func(context.Context) error { return actioncable.ErrReject }
	// A canceled context would fail on Head. Check access before opening the cursor.
	stopped, stop := context.WithCancel(ctx)
	stop()
	if _, err := actioncable.Forward[string](stopped, listener, "room", denied); !errors.Is(err, actioncable.ErrReject) {
		t.Fatal(err)
	}
	var checks int
	var revoked bool
	ch, err := actioncable.Forward[string](ctx, listener, "room", func(context.Context) error {
		checks++
		if revoked {
			return actioncable.ErrUnauthorized
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	defer ch.Close()
	for _, text := range []string{"one", "two", "three"} {
		if _, broadcastErr := log.Broadcast(ctx, "room", []byte(text)); broadcastErr != nil {
			t.Fatal(broadcastErr)
		}
	}
	var got []any
	err = ch.Stream(ctx, func(_ context.Context, value any) error {
		if revoked {
			t.Fatal("delivery after revocation", value)
		}
		got = append(got, value)
		revoked = true
		return nil
	})
	if !errors.Is(err, actioncable.ErrUnauthorized) || checks != 3 || len(got) != 1 || got[0] != "one" {
		t.Fatalf("checks %d, messages %v, error %v", checks, got, err)
	}
}

// Replaying an ID must run the subscriber's lookup even when another delivery
// of that same position is still in flight.
func TestStreamReplayPostgres(t *testing.T) {
	ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
	defer cancel()
	db := testdb.Postgres(t, cable.Migrations())
	exec := func(sql string) {
		t.Helper()
		if _, err := db.Exec(ctx, sql); err != nil {
			t.Fatal(err)
		}
	}
	exec(`create table posts(id text primary key, body text, author text, attachment text);
		insert into posts values ('p', 'hello', 'Ada', 'photo');
		create table readers(name text primary key);
		insert into readers values ('one'), ('two')`)
	log := cable.Postgres{DB: db}
	position, err := log.Broadcast(ctx, "posts", []byte("p"))
	if err != nil {
		t.Fatal(err)
	}
	listener := cable.Stream{Source: log}.Shared()
	replay := func(reader string, afterRead func(), want string) {
		t.Helper()
		sub, err := listener.Resume("posts", position-1)
		if err != nil {
			t.Fatal(err)
		}
		ch, err := actioncable.StreamFrom(sub, func(ctx context.Context, event cable.Message) (any, error) {
			if event.Position != position || string(event.Payload) != "p" {
				t.Fatalf("wrong event %+v", event)
			}
			var body string
			scanErr := db.QueryRow(ctx, `select coalesce((select concat_ws(' ',body,author,attachment)
				from posts where id=$1), 'remove')`, string(event.Payload)).Scan(&body)
			if scanErr != nil {
				return nil, scanErr
			}
			if afterRead != nil {
				afterRead()
			}
			var allowed bool
			if opErr := db.QueryRow(ctx, "select exists(select from readers where name=$1)", reader).Scan(&allowed); opErr != nil {
				return nil, opErr
			}
			if !allowed {
				return body, actioncable.ErrReject
			}
			return body, nil
		})
		if err != nil {
			t.Fatal(err)
		}
		defer ch.Close()
		stop := errors.New("one frame")
		var got []any
		err = ch.Stream(ctx, func(_ context.Context, value any) error {
			got = append(got, value)
			return stop
		})
		if want == "" {
			if len(got) != 0 || !errors.Is(err, actioncable.ErrReject) {
				t.Fatalf("revoked reader got %v, %v", got, err)
			}
		} else if len(got) != 1 || got[0] != want || !errors.Is(err, stop) {
			t.Fatalf("want %q, got %v, %v", want, got, err)
		}
	}
	replay("one", func() {
		exec("update posts set author=null")
		replay("two", nil, "hello photo")
	}, "hello Ada photo")
	replay("one", func() {
		exec("delete from readers where name='one'; update posts set body='edited', attachment=null")
		replay("two", nil, "edited")
	}, "")
	exec("delete from posts")
	replay("two", nil, "remove")
}
