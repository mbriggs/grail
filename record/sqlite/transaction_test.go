package sqlite_test

import (
	"context"
	"database/sql"
	"errors"
	"os"
	"path/filepath"
	"slices"
	"testing"
	"time"

	"github.com/mbriggs/grail/arel"
	"github.com/mbriggs/grail/internal/testcases"
	"github.com/mbriggs/grail/record"
	"github.com/mbriggs/grail/record/sqlite"
	modernc "modernc.org/sqlite"
)

func must(t testing.TB, err error) {
	t.Helper()
	if err != nil {
		t.Fatal(err)
	}
}

func open(t testing.TB) *sql.DB {
	t.Helper()
	db, err := sql.Open("sqlite", ":memory:")
	must(t, err)
	t.Cleanup(func() { testcases.Close(t, db) })
	db.SetMaxOpenConns(1)
	_, err = db.ExecContext(t.Context(), "CREATE TABLE items(id INTEGER PRIMARY KEY)")
	must(t, err)
	return db
}

func TestSavepointCallbacks(t *testing.T) {
	db := open(t)
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()
	var calls []string
	add := func(s string) func() { return func() { calls = append(calls, s) } }
	pool := sqlite.Wrap(db)
	must(t, pool.Callbacks().AfterCommit(add("immediate")))
	must(t, pool.Callbacks().AfterRollback(add("never")))
	var root, closed *sqlite.Tx
	abort := errors.New("abort")
	got, err := sqlite.Transaction(ctx, db, func(tx *sqlite.Tx) (int, error) {
		root = tx
		must(t, tx.AfterRollback(add("never")))
		must(t, tx.Callbacks().AfterCommit(add("outer")))
		_, err := tx.ExecContext(ctx, "INSERT INTO items VALUES(1)")
		must(t, err)
		val, err := sqlite.Transaction(ctx, tx, func(sp *sqlite.Tx) (int, error) {
			closed = sp
			_, execErr := sp.ExecContext(ctx, "INSERT INTO items VALUES(2)")
			must(t, execErr)
			must(t, sp.AfterCommit(add("never")))
			must(t, sp.AfterRollback(add("undone")))
			return 1, abort
		})
		if val != 0 || !errors.Is(err, abort) {
			t.Fatal(val, err)
		}
		if _, execErr := closed.ExecContext(ctx, "DELETE FROM items"); !errors.Is(execErr, sql.ErrTxDone) {
			t.Fatal(execErr)
		}
		row := closed.QueryRowContext(ctx, "DELETE FROM items RETURNING id")
		if !errors.Is(row.Err(), sql.ErrTxDone) || !errors.Is(row.Scan(&val), sql.ErrTxDone) {
			t.Fatal("unexpected closed row error", row.Err())
		}
		items := record.NewTable(record.Definition[int]{
			Dialect: arel.SQLite, Name: "items", Columns: []string{"id"},
			Dest: func(v *int) []any { return []any{v} },
		})
		if _, takeErr := items.Collection.Take(ctx, closed); !errors.Is(takeErr, sql.ErrTxDone) {
			t.Fatal(takeErr)
		}
		must(t, tx.QueryRowContext(ctx, "SELECT id FROM items").Scan(&val))
		if val != 1 {
			t.Fatal("parent changed", val)
		}
		_, err = sqlite.Transaction(ctx, tx, func(sp *sqlite.Tx) (int, error) {
			_, execErr := sp.ExecContext(ctx, "INSERT INTO items VALUES(3)")
			must(t, execErr)
			must(t, sp.AfterCommit(add("inner")))
			return sqlite.Transaction(ctx, sp, func(child *sqlite.Tx) (int, error) {
				return 1, child.AfterCommit(add("deep"))
			})
		})
		must(t, err)
		if !slices.Equal(calls, []string{"immediate", "undone"}) {
			t.Fatal(calls)
		}
		return 9, tx.AfterCommit(func() {
			var sum int
			must(t, db.QueryRowContext(ctx, "SELECT sum(id) FROM items").Scan(&sum))
			if sum != 4 {
				t.Fatal(sum)
			}
			calls = append(calls, "read")
		})
	})
	must(t, err)
	if got != 9 || !slices.Equal(calls, []string{"immediate", "undone", "outer", "inner", "deep", "read"}) {
		t.Fatal(got, calls)
	}
	for _, tx := range []*sqlite.Tx{root, closed} {
		if !errors.Is(tx.AfterCommit(add("never")), sql.ErrTxDone) || !errors.Is(tx.AfterRollback(add("never")), sql.ErrTxDone) {
			t.Fatal("registered on closed handle")
		}
	}
	native, err := db.BeginTx(ctx, nil)
	must(t, err)
	defer testcases.Rollback(t, native)
	if !errors.Is(sqlite.Wrap(native).Callbacks().AfterCommit(add("never")), record.ErrUnmanagedTransaction) {
		t.Fatal("unmanaged transaction")
	}
	// A caller can still hand Grail its own transaction as a record.Tx.
	borrowed, ok := sqlite.Wrap(native).(record.Tx)
	if !ok || !errors.Is(borrowed.AfterCommit(add("never")), record.ErrUnmanagedTransaction) || !errors.Is(borrowed.AfterRollback(add("never")), record.ErrUnmanagedTransaction) {
		t.Fatal("registered a callback on a borrowed transaction")
	}
}

func TestRollback(t *testing.T) {
	for _, mode := range []string{"error", "panic", "cancel"} {
		t.Run(mode, func(t *testing.T) {
			db := open(t)
			ctx, cancel := context.WithCancel(t.Context())
			defer cancel()
			var calls []string
			defer func() {
				p := recover()
				if mode == "panic" && p != "abort" || mode != "panic" && p != nil || !slices.Equal(calls, []string{"parent", "child"}) {
					t.Fatal(p, calls)
				}
				var count int
				must(t, db.QueryRowContext(t.Context(), "SELECT count(*) FROM items").Scan(&count))
				if count != 0 {
					t.Fatal(count)
				}
			}()
			got, err := sqlite.Transaction(ctx, db, func(tx *sqlite.Tx) (int, error) {
				must(t, tx.AfterRollback(func() { calls = append(calls, "parent") }))
				_, err := sqlite.Transaction(ctx, tx, func(sp *sqlite.Tx) (int, error) {
					_, err := sp.ExecContext(ctx, "INSERT INTO items VALUES(1)")
					must(t, err)
					must(t, sp.AfterCommit(func() { t.Error("false commit") }))
					return 1, sp.AfterRollback(func() { calls = append(calls, "child") })
				})
				must(t, err)
				switch mode {
				case "panic":
					panic("abort")
				case "cancel":
					cancel()
					return 1, nil
				default:
					return 1, errors.New("abort")
				}
			})
			if got != 0 || err == nil {
				t.Fatal(got, err)
			}
		})
	}
}

func TestCommitPanic(t *testing.T) {
	db := open(t)
	ctx := t.Context()
	defer func() {
		if p := recover(); p != "committed" {
			t.Fatal(p)
		}
		var id int
		must(t, db.QueryRowContext(t.Context(), "SELECT id FROM items").Scan(&id))
		if id != 1 {
			t.Fatal(id)
		}
	}()
	_, _ = sqlite.Transaction(ctx, db, func(tx *sqlite.Tx) (int, error) {
		_, err := tx.ExecContext(ctx, "INSERT INTO items VALUES(1)")
		must(t, err)
		must(t, tx.AfterRollback(func() { t.Error("rolled back after commit") }))
		must(t, tx.AfterCommit(func() { panic("committed") }))
		return 1, tx.AfterCommit(func() { t.Error("ran past panic") })
	})
}

func TestDeferredConstraint(t *testing.T) {
	db := open(t)
	ctx := t.Context()
	_, err := db.ExecContext(t.Context(), `PRAGMA foreign_keys=ON;
 CREATE TABLE children(parent_id INTEGER REFERENCES items(id) DEFERRABLE INITIALLY DEFERRED)`)
	must(t, err)
	rolled := 0
	result, err := sqlite.Transaction(ctx, db, func(tx *sqlite.Tx) (int, error) {
		must(t, tx.AfterRollback(func() { rolled++ }))
		_, execErr := tx.ExecContext(ctx, "INSERT INTO children VALUES(999)")
		must(t, execErr)
		return 1, tx.AfterCommit(func() { t.Error("announced a rejected commit") })
	})
	if err == nil || result != 0 {
		t.Fatal(result, err)
	}
	var count int
	must(t, db.QueryRowContext(t.Context(), "SELECT count(*) FROM children").Scan(&count))
	if count != 0 || rolled != 1 {
		t.Fatal(count, rolled)
	}
}

// OR ROLLBACK ends the native SQLite transaction. If cleanup fails and
// the caller catches the error, further writes would run in autocommit.
func TestFailedSavepointCleanup(t *testing.T) {
	db := open(t)
	ctx := t.Context()
	var parent *sqlite.Tx
	var cause error
	_, err := sqlite.Transaction(ctx, db, func(tx *sqlite.Tx) (int, error) {
		parent = tx
		_, err := tx.ExecContext(ctx, "INSERT INTO items VALUES (1)")
		must(t, err)
		return sqlite.Transaction(ctx, tx, func(tx *sqlite.Tx) (int, error) {
			_, failure := sqlite.Transaction(ctx, tx, func(child *sqlite.Tx) (int, error) {
				_, execErr := child.ExecContext(ctx, "INSERT OR ROLLBACK INTO items VALUES (1)")
				return 0, execErr
			})
			if failure == nil {
				t.Fatal("expected failed savepoint cleanup")
			}
			_, cause = sqlite.Transaction(ctx, tx, func(*sqlite.Tx) (int, error) {
				t.Fatal("entered another savepoint")
				return 0, nil
			})
			if cause == nil || !errors.Is(failure, cause) {
				t.Fatalf("missing cleanup error %v in %v", cause, failure)
			}
			check := func(op string, err error) {
				if !errors.Is(err, cause) {
					t.Errorf("%s got %v, want cleanup failure %v", op, err, cause)
				}
			}
			_, err = tx.ExecContext(ctx, "INSERT INTO items VALUES (2)")
			check("exec", err)
			_, err = parent.ExecContext(ctx, "INSERT INTO items VALUES (4)")
			check("outer exec", err)
			rows, err := tx.QueryContext(ctx, "SELECT id FROM items")
			check("query", err)
			if rows != nil {
				defer func() { must(t, rows.Close()) }()
				t.Errorf("unexpected rows after rollback failure: %v", rows.Err())
			}
			row := tx.QueryRowContext(ctx, "INSERT INTO items VALUES (3) RETURNING id")
			check("row", row.Err())
			var id int
			check("scan", row.Scan(&id))
			return 1, nil
		})
	})
	for {
		failure, ok := errors.AsType[*record.RollbackError](err)
		if !ok || errors.Is(err, cause) {
			break
		}
		err = failure.OpErr
	}
	if !errors.Is(err, cause) {
		t.Fatal(err)
	}
	var count int
	must(t, db.QueryRowContext(t.Context(), "SELECT count(*) FROM items").Scan(&count))
	if count != 0 {
		t.Errorf("%d writes escaped rollback", count)
	}
	if _, err := parent.ExecContext(ctx, "SELECT 1"); !errors.Is(err, sql.ErrTxDone) {
		t.Errorf("closed scope returned %v", err)
	}
}

func TestTransactionFunc(t *testing.T) {
	db := open(t)
	ctx := t.Context()
	stop := errors.New("stop")
	for id, cause := range []error{nil, stop} {
		err := sqlite.TransactionFunc(ctx, db, func(tx *sqlite.Tx) error {
			_, err := tx.ExecContext(ctx, "INSERT INTO items VALUES (?)", id)
			if err != nil {
				return err
			}
			return cause
		})
		if !errors.Is(err, cause) {
			t.Fatal(err)
		}
	}
	var count, id int
	must(t, db.QueryRowContext(t.Context(), "SELECT count(*), min(id) FROM items").Scan(&count, &id))
	if count != 1 || id != 0 {
		t.Fatal(count, id)
	}
}

func TestTransactionHandles(t *testing.T) {
	ctx := t.Context()
	db := open(t)
	raw, err := db.BeginTx(ctx, nil)
	must(t, err)
	defer testcases.Rollback(t, raw)
	for _, tc := range []struct {
		db   sqlite.DB
		want error
	}{
		{raw, record.ErrUnmanagedTransaction},
		{nil, record.ErrUnmanagedTransaction},
		{(*sql.DB)(nil), sql.ErrConnDone},
		{(*sqlite.Tx)(nil), sql.ErrTxDone},
		{new(sqlite.Tx), sql.ErrTxDone},
	} {
		if err := sqlite.TransactionFunc(ctx, tc.db, func(*sqlite.Tx) error {
			t.Fatal("ran work on an invalid transaction handle")
			return nil
		}); !errors.Is(err, tc.want) {
			t.Fatalf("%T: got %v, want %v", tc.db, err, tc.want)
		}
	}
}

// Limit this WAL database to the pages it already owns. SQLite can roll the
// transaction back itself on SQLITE_FULL, before database/sql calls Rollback.
func TestWALFullRecovery(t *testing.T) {
	ctx := t.Context()
	path := filepath.Join(t.TempDir(), "full.db")
	must(t, os.WriteFile(path, nil, 0600))
	db, err := sqlite.OpenPool(ctx, path, sqlite.BackgroundCheckpoints)
	must(t, err)
	defer testcases.Close(t, db)
	_, err = db.ExecContext(ctx, "CREATE TABLE files(body BLOB); PRAGMA max_page_count=2")
	must(t, err)
	committed := false
	err = sqlite.TransactionFunc(ctx, db, func(tx *sqlite.Tx) error {
		must(t, tx.AfterCommit(func() { committed = true }))
		_, writeErr := tx.ExecContext(ctx, "INSERT INTO files VALUES ('partial')")
		must(t, writeErr)
		_, writeErr = tx.ExecContext(ctx, "INSERT INTO files VALUES (zeroblob(1048576))")
		return writeErr
	})
	const sqliteFull = 13
	cause := err
	if rollback, ok := errors.AsType[*record.RollbackError](err); ok {
		cause = rollback.OpErr
	}
	failure, ok := errors.AsType[*modernc.Error](cause)
	if !ok || failure.Code() != sqliteFull || committed {
		t.Fatalf("commit=%v error=%v", committed, err)
	}
	_, err = db.ExecContext(ctx, "PRAGMA max_page_count=1024; INSERT INTO files VALUES ('retry')")
	must(t, err)
	// SQLite reports busy at once if the background checkpoint is running.
	// Only a lock the failed commit left behind would stay busy.
	var busy, log, done int
	for deadline := time.Now().Add(10 * time.Second); ; time.Sleep(time.Millisecond) {
		must(t, db.QueryRowContext(ctx, "PRAGMA wal_checkpoint(TRUNCATE)").Scan(&busy, &log, &done))
		if busy == 0 || time.Now().After(deadline) {
			break
		}
	}
	var rows string
	must(t, db.QueryRowContext(ctx, "SELECT group_concat(body) FROM files").Scan(&rows))
	if busy != 0 || rows != "retry" {
		t.Fatalf("checkpoint busy=%d, rows=%q", busy, rows)
	}
}
