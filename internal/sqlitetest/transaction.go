// Package sqlitetest opens native SQLite transactions for tests.
package sqlitetest

import (
	"context"

	"github.com/mbriggs/grail/record"
	"github.com/mbriggs/grail/record/sqlite"
)

// Transaction gives a test the native transaction, or a savepoint when
// db is already a *sqlite.Tx.
func Transaction[T any](ctx context.Context, db sqlite.DB, run func(*sqlite.Tx) (T, error)) (T, error) {
	return record.Transaction(ctx, sqlite.Wrap(db), func(tx record.Tx) (T, error) { return run(tx.(*sqlite.Tx)) })
}

// TransactionFunc is Transaction without a result.
func TransactionFunc(ctx context.Context, db sqlite.DB, run func(*sqlite.Tx) error) error {
	return sqlite.Wrap(db).Transaction(ctx, func(tx record.Tx) error { return run(tx.(*sqlite.Tx)) })
}
