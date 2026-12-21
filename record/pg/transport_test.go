package pg_test

import (
	"context"
	"errors"
	"net"
	"os"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/mbriggs/grail/internal/testcases"
	"github.com/mbriggs/grail/internal/testdb"
	"github.com/mbriggs/grail/record"
	pgdb "github.com/mbriggs/grail/record/pg"
)

func TestMain(m *testing.M) { os.Exit(testcases.Run(m, testdb.ClosePools)) }

func TestInterruptedCommit(t *testing.T) {
	for _, phase := range []string{"truncated", "stalled"} {
		t.Run(phase, func(t *testing.T) { interruptedCommit(t, phase) })
	}
}

func interruptedCommit(t *testing.T, phase string) {
	t.Helper()
	db := testdb.Postgres(t)
	ctx, stop := context.WithTimeout(t.Context(), 8*time.Second)
	defer stop()
	if _, err := db.Exec(ctx, "CREATE TABLE receipts (id int PRIMARY KEY)"); err != nil {
		t.Fatal(err)
	}
	cfg := db.Config()
	cfg.MaxConns = 1
	var replies testcases.Replies
	dial := cfg.ConnConfig.DialFunc
	cfg.ConnConfig.DialFunc = func(ctx context.Context, network, address string) (net.Conn, error) {
		conn, err := dial(ctx, network, address)
		if err != nil {
			return nil, err
		}
		return replies.Wrap(conn), nil
	}
	pool, err := pgxpool.NewWithConfig(ctx, cfg)
	if err != nil {
		t.Fatal(err)
	}
	defer pool.Close()
	request, cancel := context.WithCancel(ctx)
	defer cancel()
	var pid uint32
	var called bool
	var seen <-chan struct{}
	err = nativeTransactionFunc(request, pool, func(tx pgx.Tx) error {
		pid = tx.Conn().PgConn().PID()
		if _, execErr := tx.Exec(request, "INSERT INTO receipts VALUES(1)"); execErr != nil {
			return execErr
		}
		mark := func() { called = true }
		if hookErr := record.AfterCommit(pgdb.Wrap(tx), mark); hookErr != nil {
			return hookErr
		}
		if hookErr := record.AfterRollback(pgdb.Wrap(tx), mark); hookErr != nil {
			return hookErr
		}
		if phase == "truncated" {
			seen = replies.Truncate()
		} else {
			seen = replies.Stall()
			// Only cancel after the server actually supplied a reply.
			go func() {
				select {
				case <-seen:
					cancel()
				case <-request.Done():
				}
			}()
		}
		return nil
	})
	select {
	case <-seen:
	default:
		t.Fatalf("failed before receiving the COMMIT reply: %v", err)
	}
	if err == nil || called || ctx.Err() != nil {
		t.Fatalf("interrupted COMMIT: error=%v, hook ran=%t, deadline=%v", err, called, ctx.Err())
	}
	// A fresh query must work through the same single-slot pool. Neither
	// the abandoned connection nor a guessed callback outcome is safe.
	var next uint32
	var count int
	if err = pool.QueryRow(ctx, "SELECT pg_backend_pid(), count(*) FROM receipts").Scan(&next, &count); err != nil {
		t.Fatal(err)
	}
	if next == pid || count != 1 {
		t.Fatalf("backend %d -> %d, durable receipts=%d", pid, next, count)
	}
}

func TestServerTimeoutRecovery(t *testing.T) {
	db := testdb.Postgres(t)
	ctx, cancel := context.WithTimeout(t.Context(), 8*time.Second)
	defer cancel()
	if _, err := db.Exec(ctx, "CREATE TABLE receipts (id int PRIMARY KEY)"); err != nil {
		t.Fatal(err)
	}
	locker, err := db.Begin(ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer testdb.RollbackContext(ctx, t, locker)
	if _, err = locker.Exec(ctx, "SELECT pg_advisory_xact_lock(5812, 7)"); err != nil {
		t.Fatal(err)
	}
	conn, err := db.Acquire(ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Release()
	for _, tc := range []struct{ setting, stmt, code string }{
		{"SET LOCAL lock_timeout='50ms'", "SELECT pg_advisory_xact_lock(5812, 7)", "55P03"},
		{"SET LOCAL statement_timeout='50ms'", "SELECT pg_sleep(5)", "57014"},
	} {
		var rollbacks int
		err = nativeTransactionFunc(ctx, conn, func(tx pgx.Tx) error {
			if hookErr := record.AfterRollback(pgdb.Wrap(tx), func() { rollbacks++ }); hookErr != nil {
				return hookErr
			}
			if _, execErr := tx.Exec(ctx, "INSERT INTO receipts VALUES (1)"); execErr != nil {
				return execErr
			}
			if _, execErr := tx.Exec(ctx, tc.setting); execErr != nil {
				return execErr
			}
			_, execErr := tx.Exec(ctx, tc.stmt)
			return execErr
		})
		server, ok := errors.AsType[*pgconn.PgError](err)
		if !ok || server.Code != tc.code || rollbacks != 1 || ctx.Err() != nil {
			t.Fatalf("%s: %v, rollback callbacks=%d, deadline=%v", tc.setting, err, rollbacks, ctx.Err())
		}
		var n int
		if err = conn.QueryRow(ctx, "SELECT count(*) FROM receipts").Scan(&n); err != nil || n != 0 {
			t.Fatalf("after %s: %d receipts, %v", tc.setting, n, err)
		}
	}
}
