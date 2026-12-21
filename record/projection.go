package record

import (
	"context"
	"database/sql"

	"github.com/mbriggs/grail/arel"
	"github.com/mbriggs/grail/internal/sqlcore"
)

// Pluck reads only the selected expressions, without loading associations.
func Pluck[R any](ctx context.Context, db DB, p arel.Selection[R]) ([]R, error) {
	if rows, known, err := sqlcore.KnownRows(p); known {
		if _, _, buildErr := p.BuildFor(projectionDialect(db)); buildErr != nil {
			return nil, buildErr
		}
		return rows, err
	}
	return Scan(ctx, db, p, p.Destinations)
}

// Pick reads at most one projected row in query order. No match returns sql.ErrNoRows.
func Pick[R any](ctx context.Context, db DB, p arel.Selection[R]) (R, error) {
	var row R
	text, args, buildErr := p.BuildFirstFor(projectionDialect(db))
	if buildErr != nil {
		return row, buildErr
	}
	if rows, known, err := sqlcore.KnownRows(p); known {
		if err != nil {
			return row, err
		}
		if len(rows) == 0 {
			return row, sql.ErrNoRows
		}
		return rows[0], nil
	}
	err := ScanRow(ctx, db, text, args, p.Destinations(&row)...)
	if err != nil {
		var zero R
		return zero, err
	}
	return row, nil
}

// PluckNull preserves SQL NULL, including empty aggregates and window boundaries.
func PluckNull[V any](ctx context.Context, db DB, p arel.Projection[V]) ([]*V, error) {
	return Pluck(ctx, db, sqlcore.Nullable(p))
}

// PickNull distinguishes a NULL value (nil, nil) from no row (nil, sql.ErrNoRows).
func PickNull[V any](ctx context.Context, db DB, p arel.Projection[V]) (*V, error) {
	return Pick(ctx, db, sqlcore.Nullable(p))
}

// Known-empty projections still compile even without an execution handle.
func projectionDialect(db DB) arel.Dialect {
	if db == nil {
		return arel.PostgreSQL
	}
	return db.Dialect()
}
