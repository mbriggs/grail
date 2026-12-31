// Package sqlite adapts database/sql handles for record. Applications register
// their preferred SQLite driver.
package sqlite

import (
	"context"
	"database/sql"
	"errors"
	"slices"

	"github.com/mbriggs/grail/arel"
	"github.com/mbriggs/grail/internal/sqlcore/ast"
	"github.com/mbriggs/grail/record"
)

// DB is the read API shared by database/sql pools, connections and transactions.
type DB interface {
	QueryContext(context.Context, string, ...any) (*sql.Rows, error)
}

// execer is the native SQLite write API.
type execer interface {
	ExecContext(context.Context, string, ...any) (sql.Result, error)
}

type handle struct{ db DB }
type borrowedTx struct{ handle }
type cursor struct{ *sql.Rows }

func (r cursor) Scan(dest ...any) error {
	for _, d := range dest {
		switch d.(type) {
		case *sql.RawBytes, **sql.RawBytes:
			return errors.New("sqlite: use []byte instead of sql.RawBytes")
		}
	}
	return r.Rows.Scan(scanDestinations(slices.Clone(dest))...)
}

// Pool owns the database opened by Open. Wrap instead to borrow an existing pool.
type Pool struct {
	handle
}

func (p *Pool) Close() error { return p.SQLitePool().Close() }

// SQLitePool borrows the native pool. Its lifetime is controlled by Close.
func (p *Pool) SQLitePool() *sql.DB {
	if p == nil {
		return nil
	}
	return p.handle.SQLitePool()
}

func (h handle) SQLitePool() *sql.DB {
	pool, _ := h.db.(*sql.DB)
	return pool
}

// Open opens an existing SQLite file. Applications register their SQLite driver.
func Open(ctx context.Context, path string, options ...Option) (*Pool, error) {
	db, err := OpenPool(ctx, path, options...)
	if err != nil {
		return nil, err
	}
	return &Pool{handle{db}}, nil
}

// UnwrapPool borrows a native SQLite pool. A transaction cannot be used
// here because acquiring another connection would escape its scope.
func UnwrapPool(db record.DB) (*sql.DB, error) {
	var pool *sql.DB
	switch h := db.(type) {
	case *Pool:
		pool = h.SQLitePool()
	case handle:
		pool = h.SQLitePool()
	default:
		if db != nil && db.Dialect() != arel.SQLite {
			return nil, record.ErrDialectMismatch
		}
	}
	if pool == nil {
		return nil, errors.New("sqlite: expected a database pool")
	}
	return pool, nil
}

// Wrap borrows a pool or transaction. Commit callbacks on unmanaged transactions
// fail because the adapter cannot observe the outcome.
func Wrap(db DB) record.DB {
	switch t := db.(type) {
	case *Tx:
		return t
	case *sql.Tx:
		return borrowedTx{handle{t}}
	}
	return handle{db}
}

// Unwrap borrows the native transaction for SQLite-specific operations.
// The caller must not close it or retain it beyond the callback.
func Unwrap(tx record.Tx) (*sql.Tx, error) {
	switch t := tx.(type) {
	case *Tx:
		if err := t.check(); err != nil {
			return nil, err
		}
		return t.native, nil
	case borrowedTx:
		return t.db.(*sql.Tx), nil
	default:
		return nil, record.ErrDialectMismatch
	}
}

func (handle) Dialect() arel.Dialect { return arel.SQLite }

// encoded gives times in your own SQL the format of generated statements. The driver
// would write the caller's zone, which doesn't compare with stored values.
func encoded(args []any) []any {
	out := make([]any, len(args))
	for i, arg := range args {
		out[i] = ast.SQLiteArgument(arg)
	}
	return out
}

func (h handle) Query(ctx context.Context, q string, args ...any) (record.Rows, error) {
	//nolint:rowserrcheck // The caller owns the returned cursor and checks Err after iteration.
	rows, err := h.db.QueryContext(ctx, q, encoded(args)...)
	if err != nil {
		return nil, err
	}
	return cursor{rows}, nil
}

func (h handle) Exec(ctx context.Context, q string, args ...any) (int64, error) {
	writer, ok := h.db.(execer)
	if !ok {
		return 0, errors.New("sqlite: read-only handle")
	}
	result, err := writer.ExecContext(ctx, q, encoded(args)...)
	if err != nil {
		return 0, err
	}
	return result.RowsAffected()
}

func (h borrowedTx) AfterCommit(f func()) error   { return h.Callbacks().AfterCommit(f) }
func (h borrowedTx) AfterRollback(f func()) error { return h.Callbacks().AfterRollback(f) }

func (h handle) Transaction(ctx context.Context, run func(record.Tx) error) error {
	return transactionFunc(ctx, h.db, func(tx *Tx) error { return run(tx) })
}

func (*Tx) Dialect() arel.Dialect { return arel.SQLite }

func (tx *Tx) Query(ctx context.Context, query string, args ...any) (record.Rows, error) {
	return handle{tx}.Query(ctx, query, args...)
}

func (tx *Tx) Exec(ctx context.Context, query string, args ...any) (int64, error) {
	return handle{tx}.Exec(ctx, query, args...)
}

func (tx *Tx) Transaction(ctx context.Context, run func(record.Tx) error) error {
	return handle{tx}.Transaction(ctx, run)
}
