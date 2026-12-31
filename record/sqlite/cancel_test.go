package sqlite_test

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"slices"
	"testing"
	"time"

	"github.com/mbriggs/grail/internal/errtree"
	"github.com/mbriggs/grail/record/sqlite"
)

// database/sql rolls the whole transaction back when its context ends. A savepoint then
// has nothing left to undo, and the caller must see the cancellation.
func TestCancelInSavepoint(t *testing.T) {
	db := open(t)
	var calls []string
	watch := func(tx *sqlite.Tx, name string) {
		must(t, tx.AfterCommit(func() { calls = append(calls, name+" commit") }))
		must(t, tx.AfterRollback(func() {
			// The only connection must be free again by now.
			ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
			defer cancel()
			var rows int
			if err := db.QueryRowContext(ctx, "SELECT count(*) FROM items").Scan(&rows); err != nil || rows != 0 {
				t.Error(name, rows, err)
			}
			calls = append(calls, name)
		}))
	}
	// ended waits until database/sql has rolled back.
	ended := func(tx *sqlite.Tx) error {
		for {
			if _, err := tx.ExecContext(context.WithoutCancel(t.Context()), "SELECT 1"); err != nil {
				return err
			}
			time.Sleep(time.Millisecond)
		}
	}
	for _, own := range []bool{false, true} { // Whether the savepoint has a context of its own.
		calls = nil
		ctx, cancel := context.WithCancel(t.Context())
		err := sqlite.TransactionFunc(ctx, db, func(tx *sqlite.Tx) error {
			watch(tx, "outer")
			inner := ctx
			if own {
				inner = t.Context() //nolint:contextcheck // It must outlive the transaction's.
			}
			err := sqlite.TransactionFunc(inner, tx, func(child *sqlite.Tx) error {
				watch(child, "child")
				return sqlite.TransactionFunc(inner, child, func(grandchild *sqlite.Tx) error {
					watch(grandchild, "grandchild")
					_, err := grandchild.ExecContext(inner, "INSERT INTO items VALUES(1)")
					must(t, err)
					cancel()
					return fmt.Errorf("load: %w", ended(grandchild))
				})
			})
			if _, again := tx.ExecContext(t.Context(), "INSERT INTO items VALUES(2)"); !errors.Is(again, context.Canceled) {
				t.Error("the outer transaction went on:", again)
			}
			return fmt.Errorf("save: %w", err)
		})
		cancel()
		if !errors.Is(err, context.Canceled) || errors.Is(err, sql.ErrTxDone) || !errtree.Single(err, nil) || !slices.Equal(calls, []string{"outer", "child", "grandchild"}) {
			t.Errorf("own context %v: %v, callbacks %v", own, err, calls)
		}
	}
}
