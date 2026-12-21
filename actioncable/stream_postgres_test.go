//go:build !grail_sqlite

package actioncable_test

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/mbriggs/grail/actioncable"
	"github.com/mbriggs/grail/cable"
	"github.com/mbriggs/grail/internal/testdb"
	"github.com/mbriggs/grail/record/pg"
)

func TestForwardPostgres(t *testing.T) {
	exerciseForward(t, cable.Postgres{DB: pg.Wrap(testdb.Postgres(t, cable.Migrations()))})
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
	log := cable.Postgres{DB: pg.Wrap(db)}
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
