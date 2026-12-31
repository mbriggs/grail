package pg_test

import (
	"cmp"
	"context"
	"database/sql"
	"errors"
	"fmt"
	"slices"
	"testing"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/mbriggs/grail/internal/errtree"
	"github.com/mbriggs/grail/internal/testdb"
	"github.com/mbriggs/grail/record"
	pgdb "github.com/mbriggs/grail/record/pg"
)

// Canceling a statement closes its connection, so ROLLBACK can't be sent. Without a
// COMMIT the server still undoes the work, whichever scope was running.
func TestCancelDuringStatement(t *testing.T) {
	pool := testdb.Postgres(t)
	cfg := pool.Config()
	cfg.MaxConns = 1 // A connection that isn't given back would stop the next case.
	one, openErr := pgxpool.NewWithConfig(t.Context(), cfg)
	if openErr != nil {
		t.Fatal(openErr)
	}
	defer one.Close()
	if _, err := one.Exec(t.Context(), "CREATE TABLE items(id int)"); err != nil {
		t.Fatal(err)
	}
	db := pgdb.Wrap(one)
	var calls []string
	watch := func(tx record.Tx, name string) error {
		return errors.Join(tx.Callbacks().AfterCommit(func() { calls = append(calls, name+" commit") }),
			tx.Callbacks().AfterRollback(func() { calls = append(calls, name) }))
	}
	sleep := func(ctx context.Context, tx record.Tx) error {
		ctx, cancel := context.WithTimeout(ctx, 50*time.Millisecond)
		defer cancel()
		_, insert := tx.Exec(ctx, "INSERT INTO items VALUES(1)")
		_, sleep := tx.Exec(ctx, "SELECT pg_sleep(30)")
		return cmp.Or(insert, sleep)
	}
	for _, tt := range []struct {
		name string
		run  func(context.Context, record.Tx) error
		want []string
	}{
		{"outer", sleep, []string{"outer"}},
		{"nested", func(ctx context.Context, tx record.Tx) error {
			err := tx.Transaction(ctx, func(child record.Tx) error {
				if err := watch(child, "child"); err != nil {
					return err
				}
				return child.Transaction(ctx, func(grandchild record.Tx) error {
					return errors.Join(watch(grandchild, "grandchild"), sleep(ctx, grandchild))
				})
			})
			return fmt.Errorf("save: %w", err)
		}, []string{"outer", "child", "grandchild"}},
		{"after a release", func(ctx context.Context, tx record.Tx) error {
			if err := tx.Transaction(ctx, func(child record.Tx) error { return watch(child, "child") }); err != nil {
				return err
			}
			return sleep(ctx, tx)
		}, []string{"outer", "child"}},
	} {
		calls = nil
		ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
		err := db.Transaction(ctx, func(tx record.Tx) error {
			return errors.Join(watch(tx, "outer"), tt.run(ctx, tx))
		})
		cancel()
		if !errors.Is(err, context.DeadlineExceeded) || !errtree.Single(err, nil) || !slices.Equal(calls, tt.want) {
			t.Errorf("%s: %v, callbacks %v", tt.name, err, calls)
		}
	}
	// The caller can't go on and commit after a canceled savepoint took the connection.
	calls = nil
	err := db.Transaction(t.Context(), func(tx record.Tx) error {
		_ = tx.Transaction(t.Context(), func(child record.Tx) error { return errors.Join(watch(child, "child"), sleep(t.Context(), child)) })
		return watch(tx, "outer")
	})
	if err == nil || !slices.Equal(calls, []string{"child", "outer"}) {
		t.Errorf("ignored: %v, callbacks %v", err, calls)
	}
	var rows int
	if err := one.QueryRow(t.Context(), "SELECT count(*) FROM items").Scan(&rows); err != nil || rows != 0 {
		t.Error(rows, err)
	}
}

// A caller that handles a missing row would go on using the transaction. If that is gone,
// it must not see a missing row.
func TestLostConnectionHidesExpectedError(t *testing.T) {
	db := pgdb.Wrap(testdb.Postgres(t))
	for _, lose := range []bool{false, true} {
		var nested error
		err := db.Transaction(t.Context(), func(tx record.Tx) error {
			nested = tx.Transaction(t.Context(), func(child record.Tx) error {
				if lose {
					_, _ = child.Exec(t.Context(), "SELECT pg_terminate_backend(pg_backend_pid())")
				}
				return sql.ErrNoRows
			})
			return nil
		})
		_, failed := errors.AsType[*record.RollbackError](nested)
		if failed != lose || errtree.Only(nested, sql.ErrNoRows) == lose || (err != nil) != lose {
			t.Errorf("connection lost %v: savepoint %v, transaction %v", lose, nested, err)
		}
	}
}

// A savepoint that ignored a failed statement can't be released, and here there is no
// connection to roll it back on either.
func TestLostConnectionBeforeRelease(t *testing.T) {
	pool := testdb.Postgres(t)
	undone := false
	err := pgdb.Wrap(pool).Transaction(t.Context(), func(tx record.Tx) error {
		return tx.Transaction(t.Context(), func(child record.Tx) error {
			var backend int
			if err := record.ScanRow(t.Context(), child, "SELECT pg_backend_pid()", nil, &backend); err != nil {
				return err
			}
			_, broken := child.Exec(t.Context(), "SELECT broken")
			_, kill := pool.Exec(t.Context(), "SELECT pg_terminate_backend($1, 5000)", backend)
			_, lost := child.Exec(t.Context(), "SELECT 1")
			if broken == nil || kill != nil || lost == nil {
				t.Error(broken, kill, lost)
			}
			return child.Callbacks().AfterRollback(func() { undone = true })
		})
	})
	if err == nil || !undone {
		t.Error(err, undone)
	}
}
