// Package sqlrow reads a single row from native and managed database/sql handles.
package sqlrow

import (
	"context"
	"database/sql"
	"errors"

	"github.com/mbriggs/grail/internal/errtree"
)

type Queryer interface {
	QueryContext(context.Context, string, ...any) (*sql.Rows, error)
}

// Scan uses the native single-row path when available. A managed savepoint
// checks its lifetime in QueryContext before consulting the parent.
func Scan(ctx context.Context, db Queryer, query string, args []any, dest ...any) (failure error) {
	if native, ok := db.(interface {
		QueryRowContext(context.Context, string, ...any) *sql.Row
	}); ok {
		return native.QueryRowContext(ctx, query, args...).Scan(dest...)
	}
	for _, d := range dest {
		if _, ok := d.(*sql.RawBytes); ok {
			return errors.New("sql: RawBytes not allowed on Row.Scan")
		}
	}
	rows, err := db.QueryContext(ctx, query, args...)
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
	if err := rows.Scan(dest...); err != nil {
		return err
	}
	return nil
}
