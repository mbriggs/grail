package record

import (
	"context"

	"github.com/jackc/pgx/v5"
	"github.com/mbriggs/grail/arel"
)

func scanSelection[R any](p arel.Selection[R]) pgx.RowToFunc[R] {
	return func(row pgx.CollectableRow) (R, error) {
		var result R
		err := row.Scan(p.Destinations(&result)...)
		return result, err
	}
}

// Pluck reads only the selected expressions, without loading associations.
func Pluck[R any](ctx context.Context, db DB, p arel.Selection[R]) ([]R, error) {
	text, args, buildErr := p.BuildFor(arel.PostgreSQL)
	if buildErr != nil {
		return nil, buildErr
	}
	if rows, known, err := arel.KnownRows(p); known {
		return rows, err
	}
	rows, err := db.Query(ctx, text, args...)
	if err != nil {
		return nil, err
	}
	return pgx.CollectRows(rows, scanSelection(p))
}

// Pick reads at most one projected row in query order. No match returns pgx.ErrNoRows.
func Pick[R any](ctx context.Context, db DB, p arel.Selection[R]) (R, error) {
	var zero R
	text, args, buildErr := p.BuildFirstFor(arel.PostgreSQL)
	if buildErr != nil {
		return zero, buildErr
	}
	if rows, known, err := arel.KnownRows(p); known {
		if err != nil {
			return zero, err
		}
		if len(rows) == 0 {
			return zero, pgx.ErrNoRows
		}
		return rows[0], nil
	}
	rows, err := db.Query(ctx, text, args...)
	if err != nil {
		return zero, err
	}
	return pgx.CollectOneRow(rows, scanSelection(p))
}

// PluckNull preserves SQL NULL, including empty aggregates and window boundaries.
func PluckNull[V any](ctx context.Context, db DB, p arel.Projection[V]) ([]*V, error) {
	return Pluck(ctx, db, arel.Nullable(p))
}

// PickNull distinguishes a NULL value (nil, nil) from no row (nil, pgx.ErrNoRows).
func PickNull[V any](ctx context.Context, db DB, p arel.Projection[V]) (*V, error) {
	return Pick(ctx, db, arel.Nullable(p))
}
