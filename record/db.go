// Package record executes generated model queries on a database or a managed
// transaction. Choose the database adapter when opening a connection.
package record

import (
	"context"
	"database/sql"
	"errors"

	"github.com/mbriggs/grail/arel"
	"github.com/mbriggs/grail/internal/errtree"
)

// RollbackError preserves a failed operation and its cleanup error.
type RollbackError = errtree.RollbackError

// DB runs SQL and scopes nested work. The owner of the underlying pool closes it.
type DB interface {
	Dialect() arel.Dialect
	Query(context.Context, string, ...any) (Rows, error)
	Exec(context.Context, string, ...any) (int64, error)
	Transaction(context.Context, func(Tx) error) error
	Callbacks() TransactionCallbacks
}

// Tx is valid during a transaction callback. Its caller owns the boundary.
// Callbacks run after the outermost transaction ends. Rolling back this
// transaction or an enclosing one discards its AfterCommit callbacks.
type Tx interface {
	DB
	AfterCommit(func()) error
	AfterRollback(func()) error
}

// Rows owns the active cursor until Close. Always check Err after iteration.
type Rows interface {
	Next() bool
	Scan(...any) error
	Err() error
	Close() error
}

// ErrDialectMismatch means a generated model was used with the wrong database.
var ErrDialectMismatch = errors.New("record: database dialect mismatch")

// Transaction is for work with a result. For work that returns only an error, call
// db.Transaction. This one returns the callback result only after a successful commit or
// savepoint release. A nested success remains subject to the outer transaction.
func Transaction[T any](ctx context.Context, db DB, run func(Tx) (T, error)) (T, error) {
	var result T
	err := db.Transaction(ctx, func(tx Tx) error {
		var err error
		result, err = run(tx)
		return err
	})
	if err != nil {
		var zero T
		return zero, err
	}
	return result, nil
}

// ScanRow scans the first row and propagates cursor cleanup errors.
func ScanRow(ctx context.Context, db DB, query string, args []any, dest ...any) (failure error) {
	for _, dst := range dest {
		if _, ok := dst.(*sql.RawBytes); ok {
			return errors.New("record: use []byte for a single row")
		}
	}
	rows, err := db.Query(ctx, query, args...)
	if err != nil {
		return err
	}
	defer func() { errtree.Append(&failure, rows.Close()) }()
	if !rows.Next() {
		if err := rows.Err(); err != nil {
			return err
		}
		return sql.ErrNoRows
	}
	return rows.Scan(dest...)
}

// Scanner reads the current row. It is only valid within its callback.
type Scanner interface{ Scan(...any) error }

// VisitRows streams query results, stopping at the first visitor error.
func VisitRows(ctx context.Context, db DB, query string, args []any, visit func(Scanner) error) (failure error) {
	if visit == nil {
		return errors.New("record: missing row visitor")
	}
	rows, err := db.Query(ctx, query, args...)
	if err != nil {
		return err
	}
	defer func() { errtree.Append(&failure, rows.Close()) }()
	for rows.Next() {
		if err := visit(rows); err != nil {
			return err
		}
	}
	return rows.Err()
}

// Collect decodes a checked SQL query in row order.
func Collect[T any](ctx context.Context, db DB, query string, args []any, decode func(Scanner) (T, error)) ([]T, error) {
	if decode == nil {
		return nil, errors.New("record: missing row decoder")
	}
	results := []T{}
	err := VisitRows(ctx, db, query, args, func(row Scanner) error {
		item, err := decode(row)
		if err == nil {
			results = append(results, item)
		}
		return err
	})
	if err != nil {
		return nil, err
	}
	return results, nil
}
