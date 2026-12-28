package pgproxy_test

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/mbriggs/grail/internal/testcases/pgproxy"
	"github.com/mbriggs/grail/internal/testdb"
)

func TestOpen(t *testing.T) {
	t.Parallel()
	pool, proxy := pgproxy.Open(t, testdb.Postgres(t), nil)
	defer pool.Close()
	if err := pool.Ping(t.Context()); err != nil {
		t.Fatal(err)
	}
	proxy.Freeze()
	ctx, cancel := context.WithTimeout(t.Context(), 100*time.Millisecond)
	defer cancel()
	if err := pool.Ping(ctx); !errors.Is(err, context.DeadlineExceeded) {
		t.Fatal(err)
	}
	proxy.Drop()
	if err := pool.Ping(t.Context()); err == nil || errors.Is(err, context.DeadlineExceeded) {
		t.Fatal(err)
	}
	proxy.Heal()
	if err := pool.Ping(t.Context()); err != nil {
		t.Fatal(err)
	}
}
