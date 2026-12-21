package actioncable_test

import (
	"context"
	"encoding/json"
	"net/http"
	"testing"
	"time"

	"github.com/mbriggs/grail/actioncable"
	"github.com/mbriggs/grail/cable"
	"github.com/mbriggs/grail/internal/testdb"
	"github.com/mbriggs/grail/record/pg"
	_ "modernc.org/sqlite"
)

func TestRemotePostgres(t *testing.T) {
	db := testdb.Postgres(t, cable.Migrations())
	exerciseRemote(t, cable.Log{DB: pg.Wrap(db)})
}

func TestRemoteInterruptsAction(t *testing.T) {
	db := testdb.Postgres(t, cable.Migrations())
	log := cable.Log{DB: pg.Wrap(db)}
	listener := &cable.Listener{Source: log, PollInterval: 10 * time.Millisecond}
	const target actioncable.RemoteID = "session:12"
	entered, closed := make(chan struct{}), make(chan struct{})
	s := &actioncable.Server{Listener: listener, Connect: func(r *http.Request) (actioncable.Connection, error) {
		return actioncable.Connection{Remote: target, Close: func() { close(closed) }, Channels: map[string]actioncable.Subscribe{
			"Slow": func(context.Context, json.RawMessage) (actioncable.Channel, error) {
				return actioncable.Channel{Actions: map[string]actioncable.Action{
					"wait": func(ctx context.Context, _ json.RawMessage) (any, error) {
						close(entered)
						<-ctx.Done()
						return nil, ctx.Err()
					},
				}}, nil
			},
		}}, nil
	}}
	c := open(t, s)
	c.expect("welcome", "")
	const id = `{"channel":"Slow"}`
	c.send("subscribe", id, "")
	c.expect("confirm_subscription", id)
	c.send("message", id, `{"action":"wait"}`)
	select {
	case <-entered:
	case <-c.ctx.Done():
		t.Fatal(c.ctx.Err())
	}
	tx, err := db.Begin(c.ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer testdb.Rollback(t, tx)
	if err := target.Disconnect(c.ctx, cable.Log{DB: pg.Wrap(tx)}, true); err != nil {
		t.Fatal(err)
	}
	if err := tx.Rollback(c.ctx); err != nil {
		t.Fatal(err)
	}
	if err := target.Disconnect(c.ctx, log, false); err != nil {
		t.Fatal(err)
	}
	f := c.expect("disconnect", "")
	if f.Reason != "remote" || f.Reconnect == nil || *f.Reconnect {
		t.Fatal(f)
	}
	select {
	case <-closed:
	default:
		t.Fatal("connection cleanup still pending")
	}
}
