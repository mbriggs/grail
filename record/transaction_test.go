package record_test

import (
	"context"
	"errors"
	"slices"
	"testing"

	"github.com/jackc/pgx/v5"
	"github.com/mbriggs/grail/internal/testdb"
	"github.com/mbriggs/grail/record"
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
	must(record.AfterCommit(db, add("immediate")))
	must(record.AfterRollback(db, add("never")))
	abort := errors.New("abort")
	var closed pgx.Tx
	result, err := record.TransactionTx(ctx, db, pgx.TxOptions{IsoLevel: pgx.RepeatableRead}, func(tx pgx.Tx) (int, error) {
		closed = tx
		must(record.AfterCommit(tx, add("outer")))
		must(record.AfterRollback(tx, add("never")))
		_, err := record.Transaction(ctx, tx, func(sp pgx.Tx) (int, error) {
			must(record.AfterCommit(sp, add("never")))
			must(record.AfterRollback(sp, add("undo")))
			return 1, abort
		})
		if !errors.Is(err, abort) {
			t.Fatal(err)
		}
		must(pgx.BeginFunc(ctx, tx, func(sp pgx.Tx) error {
			must(record.AfterRollback(sp, add("never")))
			return record.AfterCommit(sp, add("inner"))
		}))
		if !slices.Equal(calls, []string{"immediate", "undo"}) {
			t.Fatal(calls)
		}
		must(record.AfterCommit(tx, add("last")))
		return 42, nil
	})
	must(err)
	if result != 42 || !slices.Equal(calls, []string{"immediate", "undo", "outer", "inner", "last"}) {
		t.Fatal(result, calls)
	}
	for _, register := range []func(record.DB, func()) error{record.AfterCommit, record.AfterRollback} {
		if !errors.Is(register(closed, add("never")), pgx.ErrTxClosed) {
			t.Fatal("registered on closed handle")
		}
	}
	calls = nil
	result, err = record.Transaction(ctx, db, func(tx pgx.Tx) (int, error) {
		must(record.AfterRollback(tx, add("outer")))
		_, err := record.Transaction(ctx, tx, func(sp pgx.Tx) (int, error) {
			must(record.AfterCommit(sp, add("never")))
			return 1, record.AfterRollback(sp, add("inner"))
		})
		must(err)
		return 2, abort
	})
	if result != 0 || !errors.Is(err, abort) || !slices.Equal(calls, []string{"outer", "inner"}) {
		t.Fatal(result, err, calls)
	}
	native, err := db.Begin(ctx)
	must(err)
	defer native.Rollback(ctx)
	opaque := struct{ record.DB }{native}
	_, err = record.Transaction(ctx, opaque, func(sp pgx.Tx) (int, error) { return 1, record.AfterCommit(sp, add("never")) })
	if !errors.Is(err, record.ErrUnmanagedTransaction) || len(calls) != 2 {
		t.Fatal(err, calls)
	}
	_, err = record.Transaction(ctx, native.Conn(), func(tx pgx.Tx) (int, error) { t.Fatal("began inside unmanaged transaction"); return 0, nil })
	if !errors.Is(err, record.ErrUnmanagedTransaction) {
		t.Fatal(err)
	}
	_, err = record.Transaction(ctx, native, func(sp pgx.Tx) (int, error) { return 0, record.AfterCommit(sp, add("never")) })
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
			result, err := record.Transaction(ctx, db, func(tx pgx.Tx) (int, error) {
				if err := record.AfterCommit(tx, func() { t.Error("false commit") }); err != nil {
					t.Fatal(err)
				}
				if err := record.AfterRollback(tx, func() { rolled++ }); err != nil {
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

	check := func(t *testing.T, db record.DB) {
		t.Helper()
		commits := 0
		abort := errors.New("undo inner insert")
		err := record.TransactionFunc(ctx, db, func(tx pgx.Tx) error {
			var target record.DB = tx
			if _, err := target.Exec(ctx, "INSERT INTO items VALUES (1)"); err != nil {
				return err
			}
			err := record.TransactionFunc(ctx, target, func(inner pgx.Tx) error {
				if _, err := inner.Exec(ctx, "INSERT INTO items VALUES (2)"); err != nil {
					return err
				}
				return abort
			})
			if !errors.Is(err, abort) {
				t.Fatalf("savepoint rollback: %v", err)
			}
			return record.AfterCommit(target, func() { commits++ })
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
	defer conn.Close(ctx)
	defer func() {
		if p := recover(); p != "committed" {
			t.Fatalf("panic %v", p)
		}
		if fault.Prefix == "" {
			t.Fatal("issued ROLLBACK after COMMIT")
		}
		var id int
		if err := conn.QueryRow(ctx, "SELECT id FROM committed").Scan(&id); err != nil || id != 1 {
			t.Fatal(id, err)
		}
	}()
	err = record.TransactionFunc(ctx, conn, func(tx pgx.Tx) error {
		if _, err := tx.Exec(ctx, "CREATE TEMP TABLE committed AS SELECT 1 AS id"); err != nil {
			return err
		}
		if err := record.AfterRollback(tx, func() { t.Error("rolled back after commit") }); err != nil {
			return err
		}
		if err := record.AfterCommit(tx, func() { panic("committed") }); err != nil {
			return err
		}
		return record.AfterCommit(tx, func() { t.Error("ran past panic") })
	})
	t.Errorf("commit returned %v", err)
}
