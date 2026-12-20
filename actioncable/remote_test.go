package actioncable_test

import (
	"context"
	"database/sql"
	"encoding/json"
	"io/fs"
	"net/http"
	"path/filepath"
	"testing"
	"time"

	"github.com/mbriggs/grail/actioncable"
	"github.com/mbriggs/grail/cable"
	"github.com/mbriggs/grail/internal/testcases"
	"github.com/mbriggs/grail/internal/testdb"
	"github.com/mbriggs/grail/migrate"
	_ "modernc.org/sqlite"
)

func TestRemotePostgres(t *testing.T) {
	db := testdb.Postgres(t, cable.Migrations())
	exerciseRemote(t, cable.Postgres{DB: db})
}

func TestRemoteSQLite(t *testing.T) {
	exerciseRemote(t, sqliteLog(t))
}

func sqliteLog(t *testing.T) cable.SQLite {
	t.Helper()
	path := filepath.Join(t.TempDir(), "control.sqlite3")
	runner := migrate.Runner{SQLitePath: path, Sources: []fs.FS{cable.SQLiteMigrations()}}
	if err := runner.Migrate(t.Context()); err != nil {
		t.Fatal(err)
	}
	db, err := sql.Open("sqlite", path)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { testcases.Close(t, db) })
	db.SetMaxOpenConns(1)
	return cable.SQLite{DB: db}
}

func exerciseRemote(t *testing.T, log interface {
	cable.Reader
	actioncable.Broadcaster
	BroadcastBatch(context.Context, []cable.Broadcast) error
}) {
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()
	const one actioncable.RemoteID = "tenant:1/user:12"
	const other actioncable.RemoteID = "tenant:11/user:2"
	if err := actioncable.RemoteID("").Disconnect(ctx, log, false); err == nil {
		t.Fatal("empty target")
	}
	connect := func(id actioncable.RemoteID) client {
		listener := cable.Stream{Source: log, PollInterval: 10 * time.Millisecond}.Shared()
		s := &actioncable.Server{Heartbeat: time.Minute, Connect: func(r *http.Request) (actioncable.Connection, error) {
			sub, err := id.Subscribe(r.Context(), listener)
			return actioncable.Connection{Remote: sub}, err
		}}
		c := open(t, s)
		c.expect("welcome", "")
		return c
	}
	disconnect := func(id actioncable.RemoteID, reconnect bool, clients ...client) {
		t.Helper()
		if err := id.Disconnect(ctx, log, reconnect); err != nil {
			t.Fatal(err)
		}
		for _, c := range clients {
			f := c.expect("disconnect", "")
			if f.Reason != "remote" || f.Reconnect == nil || *f.Reconnect != reconnect {
				t.Fatalf("disconnect %+v", f)
			}
		}
	}
	a, b, unrelated := connect(one), connect(one), connect(other)
	disconnect(one, false, a, b)
	// New sockets skip the earlier command. A different identity stays connected.
	next := connect(one)
	disconnect(one, true, next)
	disconnect(other, true, unrelated)

	a, b = connect(one), connect(other)
	first, err := one.DisconnectCommand(true)
	if err != nil {
		t.Fatal(err)
	}
	second, err := other.DisconnectCommand(false)
	if err != nil {
		t.Fatal(err)
	}
	if err := log.BroadcastBatch(ctx, []cable.Broadcast{first, second}); err != nil {
		t.Fatal(err)
	}
	for c, want := range map[client]bool{a: true, b: false} {
		f := c.expect("disconnect", "")
		if f.Reason != "remote" || f.Reconnect == nil || *f.Reconnect != want {
			t.Fatalf("batched disconnect %+v", f)
		}
	}
}

func TestRemoteInterruptsAction(t *testing.T) {
	db := testdb.Postgres(t, cable.Migrations())
	log := cable.Postgres{DB: db}
	listener := cable.Stream{Source: log, PollInterval: 10 * time.Millisecond}.Shared()
	const target actioncable.RemoteID = "session:12"
	entered, closed := make(chan struct{}), make(chan struct{})
	s := &actioncable.Server{Connect: func(r *http.Request) (actioncable.Connection, error) {
		sub, err := target.Subscribe(r.Context(), listener)
		return actioncable.Connection{Remote: sub, Close: func() { close(closed) }, Channels: map[string]actioncable.Subscribe{
			"Slow": func(context.Context, json.RawMessage) (actioncable.Channel, error) {
				return actioncable.Channel{Actions: map[string]actioncable.Action{
					"wait": func(ctx context.Context, _ json.RawMessage) (any, error) {
						close(entered)
						<-ctx.Done()
						return nil, ctx.Err()
					},
				}}, nil
			},
		}}, err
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
	if err := target.Disconnect(c.ctx, cable.Postgres{DB: tx}, true); err != nil {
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

// A sign-out between authentication and Subscribe falls before the new
// cursor. Waiting for the first heartbeat would welcome a revoked user.
func TestRemoteCheckBeforeWelcome(t *testing.T) {
	log := sqliteLog(t)
	listener := cable.Stream{Source: log}.Shared()
	const id actioncable.RemoteID = "user:1"
	closed := make(chan struct{})
	s := &actioncable.Server{Connect: func(r *http.Request) (actioncable.Connection, error) {
		ctx := r.Context()
		if err := id.Disconnect(ctx, log, true); err != nil {
			return actioncable.Connection{}, err
		}
		sub, err := id.Subscribe(ctx, listener)
		return actioncable.Connection{
			Remote:        sub,
			Check:         func(context.Context) error { return actioncable.ErrUnauthorized },
			CheckInterval: time.Minute,
			Close:         func() { close(closed) },
		}, err
	}}
	frame := open(t, s).expect("disconnect", "")
	if frame.Reason != "unauthorized" || frame.Reconnect == nil || *frame.Reconnect {
		t.Fatal(frame)
	}
	select {
	case <-closed:
	default:
		t.Fatal("rejected connection still registered")
	}
}
