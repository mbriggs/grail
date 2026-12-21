package pg_test

import (
	"context"
	"errors"
	"io"
	"log/slog"
	"net"
	"os"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/jackc/pgx/v5/pgconn"
	cablepg "github.com/mbriggs/grail/cable/pg"
	"github.com/mbriggs/grail/internal/testcases"
	"github.com/mbriggs/grail/internal/testdb"
	"github.com/mbriggs/grail/record/pg"
)

func TestTopicValidation(t *testing.T) {
	for _, name := range []string{"", "a\x00b", "\xff", strings.Repeat("é", 4000)} {
		if err := cablepg.Publish(t.Context(), nil, name); err == nil {
			t.Fatal("invalid topic")
		}
	}
}

type observedConn struct {
	net.Conn
	probes chan struct{}
	armed  *atomic.Bool
}

func (c *observedConn) Write(data []byte) (int, error) {
	n, err := c.Conn.Write(data)
	if err == nil && c.armed.Load() {
		select {
		case c.probes <- struct{}{}:
		default:
		}
	}
	return n, err
}

func TestListener(t *testing.T) {
	db := testdb.Postgres(t)
	ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
	config := db.Config().ConnConfig.Copy()
	// Listen owns each dial, including the replacement after termination.
	// Inspect the transports only after Listen returns.
	dial := config.DialFunc
	var conns []net.Conn
	probes := make(chan struct{}, 2)
	var idle atomic.Bool
	config.DialFunc = func(ctx context.Context, network, addr string) (net.Conn, error) {
		c, err := dial(ctx, network, addr)
		if err == nil {
			conns = append(conns, c)
			c = &observedConn{c, probes, &idle}
		}
		return c, err
	}
	config.RuntimeParams["application_name"] = "grail_test_listener"
	config.OnNotification = func(*pgconn.PgConn, *pgconn.Notification) {
		t.Error("application callback ran on the dedicated listener")
	}
	h := &cablepg.Listener{IdleInterval: 20 * time.Millisecond, Logger: slog.New(slog.NewTextHandler(io.Discard, nil))}
	wait := func(ch <-chan struct{}) {
		t.Helper()
		select {
		case <-ctx.Done():
			t.Fatal(ctx.Err())
		case <-ch:
		}
	}
	ready := h.Ready()
	done := make(chan struct{})
	go func() { defer close(done); h.Listen(ctx, config) }()
	defer func() {
		cancel()
		select {
		case <-done:
			if len(conns) < 2 {
				t.Errorf("expected a reconnect, got %d connections", len(conns))
			}
			for i, c := range conns {
				if err := c.SetDeadline(time.Now()); !errors.Is(err, net.ErrClosed) {
					t.Errorf("listener connection %d after cancellation: %v", i, err)
				}
			}
		case <-time.After(2 * time.Second):
			t.Error("listener stuck")
		}
	}()
	wait(ready)
	wait(h.Ready())
	if config.OnNotification == nil {
		t.Fatal("caller configuration modified")
	}
	pid := func() int {
		var id int
		check(t, db.QueryRow(ctx, "SELECT pid FROM pg_stat_activity WHERE datname=current_database() AND application_name='grail_test_listener'").Scan(&id))
		return id
	}
	before := pid()
	topics := []string{"x'y", "2"}
	notices, stop := h.Subscribe(topics...)
	defer stop()
	topics[0] = "changed"
	barrier, unsub := h.Subscribe("barrier")
	defer unsub()
	tx, err := db.Begin(ctx)
	check(t, err)
	check(t, cablepg.Publish(ctx, pg.Wrap(tx), "x'y"))
	check(t, cablepg.Publish(ctx, pg.Wrap(db), "barrier"))
	wait(barrier)
	if len(notices) > 0 {
		t.Fatal("delivered uncommitted notification")
	}
	check(t, tx.Rollback(ctx))
	check(t, cablepg.Publish(ctx, pg.Wrap(db), "barrier"))
	wait(barrier)
	if len(notices) > 0 {
		t.Fatal("delivered rollback")
	}
	// No SQL runs on this dedicated connection after LISTEN. Two
	// successful writes on the same backend show the first idle ping
	// completed and the notification loop resumed.
	idle.Store(true)
	wait(probes)
	wait(probes)
	idle.Store(false)
	if pid() != before || len(notices) > 0 {
		t.Fatal("idle probe caused reconnect")
	}
	tx, err = db.Begin(ctx)
	check(t, err)
	check(t, cablepg.Publish(ctx, pg.Wrap(tx), "x'y"))
	check(t, tx.Commit(ctx))
	wait(notices)
	_, err = db.Exec(ctx, "SELECT pg_terminate_backend($1)", before)
	check(t, err)
	wait(notices)
	wait(barrier)
	if pid() == before {
		t.Fatal("no reconnect")
	}
	check(t, cablepg.Publish(ctx, pg.Wrap(db), "2"))
	wait(notices)
	stop()
	check(t, cablepg.Publish(ctx, pg.Wrap(db), "x'y"))
	check(t, cablepg.Publish(ctx, pg.Wrap(db), "barrier"))
	wait(barrier)
	if len(notices) != 0 {
		t.Fatal("unsubscribe lost original topic")
	}
}

// Keep the real PostgreSQL read side, but divert the first write after
// LISTEN to a pipe. This works even when the connection uses TLS.
type stalledWrite struct {
	net.Conn
	pipe  net.Conn
	armed *atomic.Bool
}

func (c *stalledWrite) Write(b []byte) (int, error) {
	if c.armed.Swap(false) {
		return c.pipe.Write(b)
	}
	return c.Conn.Write(b)
}

func (c *stalledWrite) SetDeadline(t time.Time) error {
	return errors.Join(c.pipe.SetDeadline(t), c.Conn.SetDeadline(t))
}

func TestListenerStalledWrites(t *testing.T) {
	db := testdb.Postgres(t)
	for _, tc := range []struct {
		name string
		idle time.Duration
	}{{"ping", 20 * time.Millisecond}, {"shutdown", time.Hour}} {
		t.Run(tc.name, func(t *testing.T) {
			ctx, cancel := context.WithTimeout(t.Context(), 3*time.Second)
			defer cancel()
			pipe, peer := net.Pipe()
			defer testcases.Close(t, pipe)
			defer testcases.Close(t, peer)
			config := db.Config().ConnConfig.Copy()
			dial := config.DialFunc
			var armed atomic.Bool
			config.DialFunc = func(ctx context.Context, network, addr string) (net.Conn, error) {
				conn, err := dial(ctx, network, addr)
				if err != nil {
					return nil, err
				}
				return &stalledWrite{Conn: conn, pipe: pipe, armed: &armed}, nil
			}
			h := &cablepg.Listener{IdleInterval: tc.idle}
			done := make(chan struct{})
			go func() { defer close(done); h.Listen(ctx, config) }()
			defer func() {
				cancel()
				select {
				case <-done:
					if armed.Load() {
						t.Error("no write attempted")
					}
				case <-time.After(2 * time.Second):
					t.Error("listener blocked on shutdown")
					testcases.Close(t, peer)
					<-done
				}
			}()
			select {
			case <-ctx.Done():
				t.Fatal(ctx.Err())
			case <-h.Ready():
			}
			armed.Store(true)
			if tc.name == "shutdown" {
				return
			}
			// Accept the ping locally without forwarding it. PostgreSQL
			// can still send a notification while pgx awaits the reply.
			check(t, peer.SetReadDeadline(time.Now().Add(time.Second)))
			_, err := peer.Read(make([]byte, 4096))
			check(t, err)
			unrelated, unsubscribe := h.Subscribe("unrelated")
			defer unsubscribe()
			signal, stop := h.Subscribe("probe")
			defer stop()
			check(t, cablepg.Publish(ctx, pg.Wrap(db), "probe"))
			select {
			case <-ctx.Done():
				t.Fatal("notification stuck behind ping")
			case <-signal:
				unsubscribe() // Wait for any in-flight reconnect broadcast.
				if len(unrelated) != 0 {
					t.Fatal("reconnect woke unrelated topic")
				}
			}
		})
	}
}

func check(t *testing.T, err error) {
	t.Helper()
	if err != nil {
		t.Fatal(err)
	}
}

func TestMain(m *testing.M) { os.Exit(testcases.Run(m, testdb.ClosePools)) }
