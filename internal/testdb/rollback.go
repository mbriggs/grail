package testdb

import (
	"context"
	"errors"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/mbriggs/grail/internal/errtree"
)

// Rollback unwinds a PostgreSQL transaction unless it already ended.
func Rollback(t testing.TB, tx pgx.Tx) {
	t.Helper()
	RollbackContext(t.Context(), t, tx)
}

// RollbackContext retains the caller's tracing values and gives cleanup
// its own deadline even if the operation timed out.
func RollbackContext(ctx context.Context, t testing.TB, tx pgx.Tx) {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 5*time.Second)
	defer cancel()
	if err := tx.Rollback(ctx); err != nil && !(errtree.Single(err, nil) && errors.Is(err, pgx.ErrTxClosed)) {
		t.Errorf("rollback: %v", err)
	}
}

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
	t.Cleanup(func() {
		ctx, cancel := context.WithTimeout(context.WithoutCancel(t.Context()), 5*time.Second)
		defer cancel()
		if closeErr := conn.Close(ctx); closeErr != nil {
			t.Errorf("close rollback connection: %v", closeErr)
		}
	})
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
