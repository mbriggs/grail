package pg_test

import (
	"context"
	"errors"
	"slices"
	"testing"

	"github.com/jackc/pgx/v5"
	"github.com/mbriggs/grail/internal/testcases"
	"github.com/mbriggs/grail/internal/testdb"
	"github.com/mbriggs/grail/record"
	pgdb "github.com/mbriggs/grail/record/pg"
)

func TestPostgresTransactionCallbacks(t *testing.T) {
	db := testdb.Postgres(t)
	ctx := t.Context()
	var calls []string
	add := func(label string) func() { return func() { calls = append(calls, label) } }
	must := func(err error) {
		t.Helper()
		if err != nil {
			t.Fatal(err)
		}
	}
	must(pgdb.Wrap(db).Callbacks().AfterCommit(add("immediate")))
	must(pgdb.Wrap(db).Callbacks().AfterRollback(add("never")))
	abort := errors.New("abort")
	var closed pgx.Tx
	result, err := pgdb.Transaction(ctx, db, pgx.TxOptions{IsoLevel: pgx.RepeatableRead}, func(tx pgx.Tx) (int, error) {
		closed = tx
		must(pgdb.Wrap(tx).Callbacks().AfterCommit(add("outer")))
		must(pgdb.Wrap(tx).Callbacks().AfterRollback(add("never")))
		_, err := nativeTransaction(ctx, tx, func(sp pgx.Tx) (int, error) {
			must(pgdb.Wrap(sp).Callbacks().AfterCommit(add("never")))
			must(pgdb.Wrap(sp).Callbacks().AfterRollback(add("undo")))
			return 1, abort
		})
		if !errors.Is(err, abort) {
			t.Fatal(err)
		}
		must(pgx.BeginFunc(ctx, tx, func(sp pgx.Tx) error {
			must(pgdb.Wrap(sp).Callbacks().AfterRollback(add("never")))
			return pgdb.Wrap(sp).Callbacks().AfterCommit(add("inner"))
		}))
		if !slices.Equal(calls, []string{"immediate", "undo"}) {
			t.Fatal(calls)
		}
		must(pgdb.WrapTx(tx).AfterCommit(add("last")))
		return 42, nil
	})
	must(err)
	if result != 42 || !slices.Equal(calls, []string{"immediate", "undo", "outer", "inner", "last"}) {
		t.Fatal(result, calls)
	}
	ended := pgdb.WrapTx(closed)
	for _, register := range []func(func()) error{ended.AfterCommit, ended.AfterRollback} {
		if !errors.Is(register(add("never")), pgx.ErrTxClosed) {
			t.Fatal("registered on closed handle")
		}
	}
	calls = nil
	result, err = nativeTransaction(ctx, db, func(tx pgx.Tx) (int, error) {
		must(pgdb.Wrap(tx).Callbacks().AfterRollback(add("outer")))
		_, transactionErr := nativeTransaction(ctx, tx, func(sp pgx.Tx) (int, error) {
			must(pgdb.Wrap(sp).Callbacks().AfterCommit(add("never")))
			return 1, pgdb.Wrap(sp).Callbacks().AfterRollback(add("inner"))
		})
		must(transactionErr)
		return 2, abort
	})
	if result != 0 || !errors.Is(err, abort) || !slices.Equal(calls, []string{"outer", "inner"}) {
		t.Fatal(result, err, calls)
	}
	native, err := db.Begin(ctx)
	must(err)
	defer testdb.Rollback(t, native)
	opaque := struct{ pgdb.DB }{native}
	_, err = nativeTransaction(ctx, opaque, func(sp pgx.Tx) (int, error) { return 1, pgdb.Wrap(sp).Callbacks().AfterCommit(add("never")) })
	if !errors.Is(err, record.ErrUnmanagedTransaction) || len(calls) != 2 {
		t.Fatal(err, calls)
	}
	_, err = nativeTransaction(ctx, native.Conn(), func(tx pgx.Tx) (int, error) { t.Fatal("began inside unmanaged transaction"); return 0, nil })
	if !errors.Is(err, record.ErrUnmanagedTransaction) {
		t.Fatal(err)
	}
	_, err = nativeTransaction(ctx, native, func(sp pgx.Tx) (int, error) { return 0, pgdb.Wrap(sp).Callbacks().AfterCommit(add("never")) })
	if !errors.Is(err, record.ErrUnmanagedTransaction) || len(calls) != 2 {
		t.Fatal(err, calls)
	}
}

func TestPostgresTransactionFailure(t *testing.T) {
	db := testdb.Postgres(t)
	ctx := t.Context()
	_, err := db.Exec(ctx, `CREATE TABLE items(id int UNIQUE DEFERRABLE INITIALLY DEFERRED)`)
	if err != nil {
		t.Fatal(err)
	}
	for _, mode := range []string{"cancel", "constraint", "panic", "aborted"} {
		t.Run(mode, func(t *testing.T) {
			ctx, cancel := context.WithCancel(t.Context())
			defer cancel()
			rolled := 0
			defer func() {
				p := recover()
				if mode == "panic" && p != "abort" || mode != "panic" && p != nil || rolled != 1 {
					t.Fatal(p, rolled)
				}
			}()
			result, err := nativeTransaction(ctx, db, func(tx pgx.Tx) (int, error) {
				if err := pgdb.Wrap(tx).Callbacks().AfterCommit(func() { t.Error("false commit") }); err != nil {
					t.Fatal(err)
				}
				if err := pgdb.Wrap(tx).Callbacks().AfterRollback(func() { rolled++ }); err != nil {
					t.Fatal(err)
				}
				switch mode {
				case "cancel":
					cancel()
				case "constraint":
					if _, err := tx.Exec(ctx, "INSERT INTO items VALUES(1),(1)"); err != nil {
						t.Fatal(err)
					}
				case "panic":
					panic("abort")
				case "aborted":
					_, _ = tx.Exec(ctx, "SELECT 1/0")
				}
				return 42, nil
			})
			if result != 0 || err == nil {
				t.Fatal(result, err)
			}
		})
	}
}

// Passing a transaction through the ordinary application interface must
// preserve its savepoint boundary and its outer commit callbacks.
func TestPostgresDBHandles(t *testing.T) {
	ctx := t.Context()
	pool := testdb.Postgres(t)
	if _, err := pool.Exec(ctx, "CREATE TABLE items (id integer)"); err != nil {
		t.Fatal(err)
	}

	check := func(t *testing.T, db pgdb.DB) {
		t.Helper()
		commits := 0
		abort := errors.New("undo inner insert")
		err := nativeTransactionFunc(ctx, db, func(tx pgx.Tx) error {
			var target pgdb.DB = tx
			if _, err := target.Exec(ctx, "INSERT INTO items VALUES (1)"); err != nil {
				return err
			}
			err := nativeTransactionFunc(ctx, target, func(inner pgx.Tx) error {
				if _, err := inner.Exec(ctx, "INSERT INTO items VALUES (2)"); err != nil {
					return err
				}
				return abort
			})
			if !errors.Is(err, abort) {
				t.Fatalf("savepoint rollback: %v", err)
			}
			return pgdb.Wrap(target).Callbacks().AfterCommit(func() { commits++ })
		})
		if err != nil || commits != 1 {
			t.Fatal(err, commits)
		}
		var count, id int
		err = db.QueryRow(ctx, "WITH removed AS (DELETE FROM items RETURNING id) SELECT count(*), min(id) FROM removed").Scan(&count, &id)
		if err != nil || count != 1 || id != 1 {
			t.Fatal(count, id, err)
		}
	}
	t.Run("pool", func(t *testing.T) { check(t, pool) })
	conn, err := pool.Acquire(ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Release()
	t.Run("acquired", func(t *testing.T) { check(t, conn) })
	t.Run("connection", func(t *testing.T) { check(t, conn.Conn()) })
}

func TestCommitPanic(t *testing.T) {
	ctx := t.Context()
	cfg := testdb.Postgres(t).Config().ConnConfig
	// A real rollback command would consume this fault. pgx should
	// reject cleanup on the closed transaction before touching the wire.
	fault := &testdb.CommandFault{Prefix: "rollback"}
	cfg.Tracer = fault
	conn, err := pgx.ConnectConfig(ctx, cfg)
	if err != nil {
		t.Fatal(err)
	}
	defer testcases.CloseContext(t, conn)
	defer func() {
		if p := recover(); p != "committed" {
			t.Fatalf("panic %v", p)
		}
		if fault.Prefix == "" {
			t.Fatal("issued ROLLBACK after COMMIT")
		}
		var id int
		if scanErr := conn.QueryRow(ctx, "SELECT id FROM committed").Scan(&id); scanErr != nil || id != 1 {
			t.Fatal(id, scanErr)
		}
	}()
	err = nativeTransactionFunc(ctx, conn, func(tx pgx.Tx) error {
		if _, execErr := tx.Exec(ctx, "CREATE TEMP TABLE committed AS SELECT 1 AS id"); execErr != nil {
			return execErr
		}
		if afterRollbackErr := pgdb.Wrap(tx).Callbacks().AfterRollback(func() { t.Error("rolled back after commit") }); afterRollbackErr != nil {
			return afterRollbackErr
		}
		if afterCommitErr := pgdb.Wrap(tx).Callbacks().AfterCommit(func() { panic("committed") }); afterCommitErr != nil {
			return afterCommitErr
		}
		return pgdb.Wrap(tx).Callbacks().AfterCommit(func() { t.Error("ran past panic") })
	})
	t.Errorf("commit returned %v", err)
}

// A tracing decorator can forward Begin without exposing the pool itself.
type tracedDB struct {
	pgdb.DB
	begins int
}

func (db *tracedDB) Begin(ctx context.Context) (pgx.Tx, error) {
	db.begins++
	return db.DB.Begin(ctx)
}

type maskedBeginner struct{ pgdb.Beginner }

func (db maskedBeginner) BeginTx(ctx context.Context, options pgx.TxOptions) (pgx.Tx, error) {
	tx, err := db.Beginner.BeginTx(ctx, options)
	if err != nil {
		return nil, err
	}
	return struct{ pgx.Tx }{tx}, nil
}

func TestTracedTransaction(t *testing.T) {
	ctx := t.Context()
	pool := testdb.Postgres(t)
	if _, err := pool.Exec(ctx, "CREATE TABLE traced_writes (id int primary key)"); err != nil {
		t.Fatal(err)
	}
	db := &tracedDB{DB: pool}
	abort := errors.New("abort")
	var calls []string
	add := func(label string) func() { return func() { calls = append(calls, label) } }
	// No Begin result yet. The same decorator could hide a transaction.
	if err := pgdb.Wrap(db).Callbacks().AfterCommit(add("early")); !errors.Is(err, record.ErrUnmanagedTransaction) {
		t.Fatal(err)
	}
	for _, commit := range []bool{true, false} {
		calls = nil
		err := nativeTransactionFunc(ctx, db, func(tx pgx.Tx) error {
			if err := pgdb.Wrap(tx).Callbacks().AfterRollback(add("outer rollback")); err != nil {
				return err
			}
			if err := pgdb.Wrap(tx).Callbacks().AfterCommit(add("outer commit")); err != nil {
				return err
			}
			child := &tracedDB{DB: tx}
			err := nativeTransactionFunc(ctx, child, func(sp pgx.Tx) error {
				if _, err := sp.Exec(ctx, "INSERT INTO traced_writes VALUES ($1)", db.begins); err != nil {
					return err
				}
				if err := pgdb.Wrap(sp).Callbacks().AfterRollback(add("inner rollback")); err != nil {
					return err
				}
				return pgdb.Wrap(sp).Callbacks().AfterCommit(add("inner commit"))
			})
			if err != nil {
				return err
			}
			if child.begins != 1 || len(calls) != 0 {
				t.Fatalf("savepoint release: begins=%d calls=%v", child.begins, calls)
			}
			if !commit {
				return abort
			}
			return nil
		})
		want := []string{"outer commit", "inner commit"}
		var cause error
		if !commit {
			want = []string{"outer rollback", "inner rollback"}
			cause = abort
		}
		if !errors.Is(err, cause) || !slices.Equal(calls, want) {
			t.Fatalf("commit=%t: %v, calls=%v", commit, err, calls)
		}
	}
	var ids []int32
	if err := pool.QueryRow(ctx, "SELECT array_agg(id) FROM traced_writes").Scan(&ids); err != nil || !slices.Equal(ids, []int32{1}) || db.begins != 2 {
		t.Fatal(ids, db.begins, err)
	}

	calls = nil
	readOnly := pgx.TxOptions{AccessMode: pgx.ReadOnly}
	register := func(tx pgx.Tx) (string, error) {
		var mode string
		if err := tx.QueryRow(ctx, "SHOW transaction_read_only").Scan(&mode); err != nil {
			return "", err
		}
		return mode, pgdb.Wrap(tx).Callbacks().AfterCommit(add("read"))
	}
	mode, err := pgdb.Transaction(ctx, struct{ pgdb.Beginner }{pool}, readOnly, register)
	if err != nil || mode != "on" || !slices.Equal(calls, []string{"read"}) {
		t.Fatal(mode, err, calls)
	}
	_, err = pgdb.Transaction(ctx, maskedBeginner{pool}, readOnly, register)
	if !errors.Is(err, record.ErrUnmanagedTransaction) || len(calls) != 1 {
		t.Fatal(err, calls)
	}

	// A wrapper may also return a native savepoint. Its release cannot
	// establish commit, even if pgx reports a healthy transaction.
	native, err := pool.Begin(ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer testdb.Rollback(t, native)
	calls = nil
	err = nativeTransactionFunc(ctx, &tracedDB{DB: native}, func(sp pgx.Tx) error {
		return pgdb.Wrap(sp).Callbacks().AfterCommit(add("unmanaged"))
	})
	if !errors.Is(err, record.ErrUnmanagedTransaction) || len(calls) != 0 {
		t.Fatal(err, calls)
	}
}

// These tests exercise pgx savepoints and connection failures inside a managed scope.
func nativeTransaction[T any](ctx context.Context, db pgdb.DB, run func(pgx.Tx) (T, error)) (T, error) {
	return record.Transaction(ctx, pgdb.Wrap(db), func(tx record.Tx) (T, error) {
		native, err := pgdb.Unwrap(tx)
		if err != nil {
			var zero T
			return zero, err
		}
		return run(native)
	})
}

func nativeTransactionFunc(ctx context.Context, db pgdb.DB, run func(pgx.Tx) error) error {
	_, err := nativeTransaction(ctx, db, func(tx pgx.Tx) (struct{}, error) { return struct{}{}, run(tx) })
	return err
}
