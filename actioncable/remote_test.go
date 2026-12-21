package actioncable_test

import (
	"context"
	"database/sql"
	"errors"
	"io/fs"
	"net/http"
	"path/filepath"
	"testing"
	"time"

	"github.com/mbriggs/grail/actioncable"
	"github.com/mbriggs/grail/cable"
	"github.com/mbriggs/grail/internal/testcases"
	"github.com/mbriggs/grail/migrate"
	"github.com/mbriggs/grail/record/sqlite"
	_ "modernc.org/sqlite"
)

func TestRemoteSQLite(t *testing.T) {
	exerciseRemote(t, sqliteLog(t))
}

func sqliteLog(t *testing.T) cable.Log {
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
	return cable.Log{DB: sqlite.Wrap(db)}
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
		listener := &cable.Listener{Source: log, PollInterval: 10 * time.Millisecond}
		s := &actioncable.Server{Listener: listener, Heartbeat: time.Minute, Connect: func(r *http.Request) (actioncable.Connection, error) {
			return actioncable.Connection{Remote: id}, nil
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

// A sign-out between authentication and Subscribe falls before the new
// cursor. Waiting for the first heartbeat would welcome a revoked user.
func TestRemoteCheckBeforeWelcome(t *testing.T) {
	log := sqliteLog(t)
	listener := &cable.Listener{Source: log}
	const id actioncable.RemoteID = "user:1"
	closed := make(chan struct{})
	s := &actioncable.Server{Listener: listener, Connect: func(r *http.Request) (actioncable.Connection, error) {
		ctx := r.Context()
		if err := id.Disconnect(ctx, log, true); err != nil {
			return actioncable.Connection{}, err
		}
		return actioncable.Connection{
			Remote:        id,
			Check:         func(context.Context) error { return actioncable.ErrUnauthorized },
			CheckInterval: time.Minute,
			Close:         func() { close(closed) },
		}, nil
	}}
	notice := open(t, s).expect("disconnect", "")
	if notice.Reason != "unauthorized" || notice.Reconnect == nil || *notice.Reconnect {
		t.Fatal(notice)
	}
	select {
	case <-closed:
	default:
		t.Fatal("rejected connection still registered")
	}
}

// Shutdown must interrupt opening the remote cursor as well as a parked read.
type blockedRemote struct {
	started chan struct{}
	stopped chan error
	opening bool
}

func (r blockedRemote) block(ctx context.Context) {
	close(r.started)
	<-ctx.Done()
	r.stopped <- ctx.Err()
}

func (r blockedRemote) Head(ctx context.Context, _ string) (int64, error) {
	if r.opening {
		r.block(ctx)
	}
	return 0, ctx.Err()
}

func (r blockedRemote) Read(ctx context.Context, _ string, _ int64, _ int) ([]cable.Message, error) {
	r.block(ctx)
	return nil, ctx.Err()
}

func TestShutdownInterruptsRemote(t *testing.T) {
	for _, stage := range []string{"head", "poll"} {
		t.Run(stage, func(t *testing.T) {
			source := blockedRemote{opening: stage == "head", started: make(chan struct{}), stopped: make(chan error, 1)}
			srv := &actioncable.Server{Listener: &cable.Listener{Source: source}, Connect: func(*http.Request) (actioncable.Connection, error) {
				return actioncable.Connection{Remote: "account:1"}, nil
			}}
			c := open(t, srv)
			if !source.opening {
				c.expect("welcome", "")
			}
			select {
			case <-source.started:
			case <-c.ctx.Done():
				t.Fatal(c.ctx.Err())
			}
			done := make(chan error, 1)
			go func() { done <- srv.Shutdown(c.ctx) }()
			if f := c.expect("disconnect", ""); f.Reason != "server_restart" {
				t.Fatal(f)
			}
			closeSocket(t, c.ws)
			if err := <-done; err != nil {
				t.Fatal(err)
			}
			select {
			case err := <-source.stopped:
				if !errors.Is(err, context.Canceled) {
					t.Fatal(err)
				}
			case <-c.ctx.Done():
				t.Fatal("shutdown left the remote database operation running")
			}
		})
	}
}
