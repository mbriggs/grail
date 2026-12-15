package testdb

import (
	"context"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"
)

// WaitForBlock returns once PostgreSQL identifies holder as a blocker of
// pid. On success the contender's result remains available after lock release.
func WaitForBlock[T any](t testing.TB, ctx context.Context, holder pgx.Tx, pid int32, done <-chan T) {
	t.Helper()
	WaitForBlockBy(t, ctx, holder, int32(holder.Conn().PgConn().PID()), pid, done)
}

// WaitForBlockBy observes a lock chain when the blocking backend is
// itself waiting and cannot run the observation query.
func WaitForBlockBy[T any](t testing.TB, ctx context.Context, observer pgx.Tx, blocker, pid int32, done <-chan T) {
	t.Helper()
	if _, bounded := ctx.Deadline(); !bounded {
		var cancel context.CancelFunc
		ctx, cancel = context.WithTimeout(ctx, 30*time.Second)
		defer cancel()
	}
	for {
		var blocked bool
		if err := observer.QueryRow(ctx, "SELECT $2::int=ANY(pg_blocking_pids($1))", pid, blocker).Scan(&blocked); err != nil {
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
