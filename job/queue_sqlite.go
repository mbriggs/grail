package job

import (
	"context"

	"github.com/mbriggs/grail/internal/jobrun"
	"github.com/mbriggs/grail/record"
	"github.com/mbriggs/grail/record/sqlite"
)

// EnqueueWith stores scheduling and priority in the caller's transaction.
func (q Queue[T]) sqliteEnqueueWith(ctx context.Context, tx record.Tx, value T, opts Options) (err error) {
	defer observeSQLiteEnqueue(ctx, string(q), tx, 0)(&opts, &err)
	if !jobrun.ValidQueue(string(q)) {
		return errSQLiteSchedule
	}
	native, err := sqliteWriterTx(tx)
	if err != nil {
		return err
	}
	return q.sqliteEnqueue(ctx, native, value, opts)
}

func (q Queue[T]) sqliteEnqueue(ctx context.Context, tx *sqlite.Tx, value T, opts Options) error {
	if err := opts.checkWaiting(string(q)); err != nil {
		return err
	}
	payload, err := jobrun.Encode(value)
	if err != nil {
		return err
	}
	env, err := sqliteEnvironment(ctx)
	if err != nil {
		return err
	}
	return sqliteEnqueueWith(ctx, tx, string(q), payload, env, opts.At, opts.StartWithin, opts.Priority, jobrun.Concurrency(opts.Concurrency), int64(opts.Batch))
}

func checkSQLite(db record.DB) error {
	if !isSQLite(db) {
		return record.ErrDialectMismatch
	}
	return nil
}

// Only the SQLite adapter can fence a savepoint and observe its outcome.
func sqliteWriterTx(tx record.Tx) (*sqlite.Tx, error) {
	if err := checkSQLite(tx); err != nil {
		return nil, err
	}
	native, ok := tx.(*sqlite.Tx)
	if !ok || native == nil {
		return nil, record.ErrUnmanagedTransaction
	}
	return native, nil
}

// sqliteTransaction opens a transaction on a pool or a savepoint on *sqlite.Tx.
func sqliteTransaction[T any](ctx context.Context, db sqlite.DB, run func(*sqlite.Tx) (T, error)) (T, error) {
	return record.Transaction(ctx, sqlite.Wrap(db), func(tx record.Tx) (T, error) { return run(tx.(*sqlite.Tx)) })
}

func sqliteTransactionFunc(ctx context.Context, db sqlite.DB, run func(*sqlite.Tx) error) error {
	return sqlite.Wrap(db).Transaction(ctx, func(tx record.Tx) error { return run(tx.(*sqlite.Tx)) })
}
