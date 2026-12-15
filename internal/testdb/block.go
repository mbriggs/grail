package testdb

import (
	"context"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"
)

// WaitForBlock returns once PostgreSQL identifies holder as a blocker of
// pid. The caller supplies a bounded context and the contender's result
// channel. On success the result remains available after lock release.
func WaitForBlock[T any](t testing.TB, ctx context.Context, holder pgx.Tx, pid int32, done <-chan T) {
	t.Helper()
	for {
		var blocked bool
		if err := holder.QueryRow(ctx, "SELECT pg_backend_pid()=ANY(pg_blocking_pids($1))", pid).Scan(&blocked); err != nil {
			t.Fatalf("waiting for backend %d: %v", pid, err)
		}
		if blocked {
			return
		}
		select {
		case early := <-done:
			t.Fatalf("backend %d finished before lock release: %v", pid, early)
		case <-time.After(time.Millisecond):
		}
	}
}
