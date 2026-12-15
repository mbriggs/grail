package testdb

import (
	"context"
	"strings"
	"testing"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
)

// CancelRollback opens a dedicated connection that cancels ROLLBACK
// before pgx sends it. The connection can be discarded after the fault.
func CancelRollback(t testing.TB, db *pgxpool.Pool) *pgx.Conn {
	t.Helper()
	cfg := db.Config().ConnConfig
	cfg.Tracer = cancelRollback{}
	conn, err := pgx.ConnectConfig(t.Context(), cfg)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { conn.Close(context.Background()) })
	return conn
}

type cancelRollback struct{}

func (cancelRollback) TraceQueryStart(ctx context.Context, _ *pgx.Conn, data pgx.TraceQueryStartData) context.Context {
	if strings.EqualFold(data.SQL, "rollback") {
		ctx, cancel := context.WithCancel(ctx)
		cancel()
		return ctx
	}
	return ctx
}

func (cancelRollback) TraceQueryEnd(context.Context, *pgx.Conn, pgx.TraceQueryEndData) {}
