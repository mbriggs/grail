package pg_test

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/mbriggs/grail/internal/testcases/pgproxy"
	"github.com/mbriggs/grail/internal/testdb"
	pgdb "github.com/mbriggs/grail/record/pg"
)

func TestClosePool(t *testing.T) {
	t.Parallel()
	if err := pgdb.ClosePool(nil, time.Second); err != nil {
		t.Fatal(err)
	}
	db := testdb.Postgres(t)
	pool, _ := pgproxy.Open(t, db, nil)
	if err := pool.Ping(t.Context()); err != nil {
		t.Fatal(err)
	}
	if err := pgdb.ClosePool(pool, 5*time.Second); err != nil {
		t.Fatal(err)
	}
	if err := pool.Ping(t.Context()); err == nil {
		t.Fatal("the pool is still open")
	}

	pool, proxy := pgproxy.Open(t, db, nil)
	borrowed, err := pool.Acquire(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	proxy.Freeze()
	start := time.Now()
	if err := pgdb.ClosePool(pool, 100*time.Millisecond); !errors.Is(err, pgdb.ErrPoolBusy) {
		t.Fatal(err)
	}
	if elapsed := time.Since(start); elapsed > 2*time.Second {
		t.Fatalf("took %v", elapsed)
	}
	proxy.Heal()
	borrowed.Release()
	pool.Close()
}

// A silent database accepts connections. The settings of a new application end the wait.
func TestSilentConnection(t *testing.T) {
	t.Parallel()
	const limit = 200 * time.Millisecond
	pool, proxy := pgproxy.Open(t, testdb.Postgres(t), func(cfg *pgxpool.Config) {
		cfg.ConnConfig.ConnectTimeout = limit
		cfg.PingTimeout = limit
		cfg.ShouldPing = func(context.Context, pgxpool.ShouldPingParams) bool { return true }
	})
	defer pool.Close()
	if err := pool.Ping(t.Context()); err != nil {
		t.Fatal(err)
	}
	proxy.Freeze()
	start := time.Now()
	// The idle connection fails its ping, and then a new one can't connect.
	if err := pool.Ping(t.Context()); err == nil {
		t.Fatal("a silent database answered")
	}
	if elapsed := time.Since(start); elapsed > 5*time.Second {
		t.Fatalf("took %v", elapsed)
	}
	proxy.Heal()
	if err := pool.Ping(t.Context()); err != nil {
		t.Fatalf("no recovery: %v", err)
	}
}
