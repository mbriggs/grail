package migrate

import (
	"context"
	"database/sql"
	"errors"
	"path/filepath"
	"testing"

	"github.com/mbriggs/grail/internal/errtree"
	_ "modernc.org/sqlite"
)

func TestSQLiteStartupLockPolicy(t *testing.T) {
	t.Parallel()
	ctx := t.Context()
	r := Runner{SQLitePath: filepath.Join(t.TempDir(), "app.sqlite3")}
	// A server and worker can both read the schema while SQLite recovers
	// a WAL. Only writers should fail immediately on a competing writer.
	for _, readOnly := range []bool{false, true, true, false} {
		want := 0
		if readOnly {
			want = 5000
		}
		err := r.sqliteSession(ctx, readOnly, func(c *sql.Conn) error {
			var ms int
			if err := c.QueryRowContext(ctx, "PRAGMA busy_timeout").Scan(&ms); err != nil {
				return err
			}
			if ms != want {
				t.Errorf("readOnly=%t busy timeout %d ms, want %d", readOnly, ms, want)
			}
			return nil
		})
		if err != nil {
			t.Fatal(err)
		}
	}
}

func TestSQLiteRollbackScope(t *testing.T) {
	t.Parallel()
	r := Runner{SQLitePath: filepath.Join(t.TempDir(), "scope.sqlite")}
	failure := errors.New("step interrupted")
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	stepErr := r.sqliteWrite(ctx, sqliteImmediate, func(ctx context.Context, c *sqliteTx) error {
		if _, err := c.ExecContext(ctx, "CREATE TABLE discarded(id INTEGER)"); err != nil {
			return err
		}
		cancel()
		return failure
	})
	if !errtree.Exact(stepErr, failure) {
		t.Fatalf("rollback inherited cancellation: %v", stepErr)
	}
	if err := r.sqliteRead(t.Context(), func(c *sql.Conn) error {
		exists, err := sqliteExists(t.Context(), c, "discarded")
		if exists {
			t.Error("interrupted migration committed")
		}
		return err
	}); err != nil {
		t.Fatal(err)
	}
	// A driver can lose transactional state after a failed statement. A
	// second rollback then fails independently of the original operation.
	err := r.sqliteWrite(t.Context(), sqliteImmediate, func(ctx context.Context, c *sqliteTx) error {
		if _, err := c.ExecContext(ctx, "ROLLBACK"); err != nil {
			return err
		}
		return failure
	})
	var rollback *errtree.RollbackError
	if !errors.As(err, &rollback) || !errtree.Exact(rollback.OpErr, failure) || rollback.RollbackErr == nil || errors.Is(err, failure) {
		t.Fatalf("rollback was hidden by the step error: %v", err)
	}
	if err := r.Initialize(t.Context()); err != nil {
		t.Fatalf("recover after rollback: %v", err)
	}
}
