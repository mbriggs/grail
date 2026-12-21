package pg

import (
	"context"
	"reflect"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/mbriggs/grail/arel"
	"github.com/mbriggs/grail/record"
)

type handle struct{ db DB }
type managed struct{ handle }
type cursor struct {
	pgx.Rows
	reported bool
}

func (r *cursor) Err() error {
	err := r.Rows.Err()
	if err != nil {
		r.reported = true
	}
	return err
}

// pgx defers server errors until the cursor is drained or closed.
func (r *cursor) Close() error {
	r.Rows.Close()
	if r.reported {
		return nil
	}
	return r.Err()
}

// Open borrows a pool. The caller remains responsible for closing it.
func Open(pool *pgxpool.Pool) record.DB { return Wrap(pool) }

// Wrap accepts a native pool, connection or transaction. Wrapping a native
// transaction cannot transfer ownership of its final commit.
func Wrap(db DB) record.DB {
	if db == nil || (reflect.ValueOf(db).Kind() == reflect.Pointer && reflect.ValueOf(db).IsNil()) {
		return nil
	}
	h := handle{db}
	if tx, ok := db.(pgx.Tx); ok {
		return WrapTx(tx)
	}
	return h
}

// WrapTx borrows a transaction for work that must join a caller's write.
// The owner still decides when to commit or roll back.
func WrapTx(tx pgx.Tx) record.Tx { return managed{handle{tx}} }

// Unwrap borrows the transaction for pgx-specific operations.
func Unwrap(tx record.Tx) (pgx.Tx, error) {
	h, ok := tx.(managed)
	if !ok {
		return nil, record.ErrDialectMismatch
	}
	native, ok := h.db.(pgx.Tx)
	if !ok {
		return nil, record.ErrUnmanagedTransaction
	}
	return native, nil
}
func (h handle) IsPool() bool        { p, ok := h.db.(*pgxpool.Pool); return ok && p != nil }
func (handle) Dialect() arel.Dialect { return arel.PostgreSQL }
func (h handle) Query(ctx context.Context, q string, args ...any) (record.Rows, error) {
	rows, err := h.db.Query(ctx, q, args...)
	if err != nil {
		return nil, err
	}
	return &cursor{Rows: rows}, nil
}
func (h handle) Exec(ctx context.Context, q string, args ...any) (int64, error) {
	tag, err := h.db.Exec(ctx, q, args...)
	return tag.RowsAffected(), err
}
func (h handle) Callbacks() record.TransactionCallbacks { return callbacks(h.db) }
func (h managed) AfterCommit(f func()) error            { return h.Callbacks().AfterCommit(f) }
func (h handle) Transaction(ctx context.Context, run func(record.Tx) error) error {
	_, err := runTransaction(ctx, h.db, h.db.Begin, func(tx pgx.Tx) (struct{}, error) { return struct{}{}, run(WrapTx(tx)) })
	return err
}
