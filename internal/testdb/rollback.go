package testdb

import (
	"context"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
)

// CancelRollback opens a dedicated connection that cancels ROLLBACK
// before pgx sends it. The connection can be discarded after the fault.
func CancelRollback(t testing.TB, db *pgxpool.Pool) *pgx.Conn {
	t.Helper()
	cfg := db.Config().ConnConfig
	cfg.Tracer = &CommandFault{Prefix: "rollback"}
	conn, err := pgx.ConnectConfig(t.Context(), cfg)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { conn.Close(context.Background()) })
	return conn
}

// CommandFault intercepts one SQL prefix on a dedicated, serial client.
// It cancels before transmission unless Drop is set with DropNextReply.
// SkipFirst lets a nested savepoint close before targeting its parent.
type CommandFault struct {
	Prefix    string
	SkipFirst bool
	Drop      *atomic.Bool
	conn      *pgx.Conn
}

func (f *CommandFault) TraceQueryStart(ctx context.Context, conn *pgx.Conn, q pgx.TraceQueryStartData) context.Context {
	if f.Prefix != "" && strings.HasPrefix(strings.ToLower(q.SQL), f.Prefix) {
		if f.SkipFirst {
			f.SkipFirst = false
			return ctx
		}
		f.Prefix = ""
		f.conn = conn
		if f.Drop != nil {
			f.Drop.Store(true)
			return ctx
		}
		canceled, cancel := context.WithCancel(ctx)
		cancel()
		return canceled
	}
	return ctx
}

func (*CommandFault) TraceQueryEnd(context.Context, *pgx.Conn, pgx.TraceQueryEndData) {}

func (f *CommandFault) Check(t testing.TB) {
	t.Helper()
	if f.conn == nil {
		t.Fatalf("did not reach %q", f.Prefix)
	}
	if f.Drop != nil && (f.Drop.Load() || !f.conn.IsClosed()) {
		t.Fatalf("reply pending=%v closed=%v", f.Drop.Load(), f.conn.IsClosed())
	}
}
