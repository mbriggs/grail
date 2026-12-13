// Package sqlrow reads a single row from native and managed database/sql handles.
package sqlrow

import (
	"context"
	"database/sql"
)

type Queryer interface {
	QueryContext(context.Context, string, ...any) (*sql.Rows, error)
}

// Use the native single-row path when available. A managed savepoint
// checks its lifetime in QueryContext before consulting the parent.
func Scan(ctx context.Context, db Queryer, query string, args []any, dest ...any) error {
	if native, ok := db.(interface {
		QueryRowContext(context.Context, string, ...any) *sql.Row
	}); ok {
		return native.QueryRowContext(ctx, query, args...).Scan(dest...)
	}
	rows, err := db.QueryContext(ctx, query, args...)
	if err != nil {
		return err
	}
	defer rows.Close()
	if !rows.Next() {
		if err := rows.Err(); err != nil {
			return err
		}
		return sql.ErrNoRows
	}
	if err := rows.Scan(dest...); err != nil {
		return err
	}
	return rows.Close()
}
