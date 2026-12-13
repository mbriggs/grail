package sqlite

import (
	"context"
	"database/sql"
	"fmt"
	"time"

	"grail/arel"
	"grail/internal/sqlrow"
)

// Pluck reads only the selected expressions, without loading associations.
func Pluck[R any](ctx context.Context, db DB, p arel.Selection[R]) ([]R, error) {
	if rows, known, err := arel.KnownRows(p); known {
		if _, _, buildErr := p.BuildFor(arel.SQLite); buildErr != nil {
			return nil, buildErr
		}
		return rows, err
	}
	return Scan(ctx, db, p, func(row *R) []any { return projectionDestinations(p.Destinations(row)) })
}

// Pick reads at most one projected row in query order. No match returns sql.ErrNoRows.
func Pick[R any](ctx context.Context, db DB, p arel.Selection[R]) (R, error) {
	var row R
	text, args, err := p.BuildFirstFor(arel.SQLite)
	if err != nil {
		return row, err
	}
	if rows, known, err := arel.KnownRows(p); known {
		if err != nil {
			return row, err
		}
		if len(rows) == 0 {
			return row, sql.ErrNoRows
		}
		return rows[0], nil
	}
	err = sqlrow.Scan(ctx, db, text, args, projectionDestinations(p.Destinations(&row))...)
	if err != nil {
		var zero R
		return zero, err
	}
	return row, nil
}

// PluckNull preserves SQL NULL, including empty aggregates and window boundaries.
func PluckNull[V any](ctx context.Context, db DB, p arel.Projection[V]) ([]*V, error) {
	return Pluck(ctx, db, arel.Nullable(p))
}

// PickNull distinguishes a NULL value (nil, nil) from no row (nil, sql.ErrNoRows).
func PickNull[V any](ctx context.Context, db DB, p arel.Projection[V]) (*V, error) {
	return Pick(ctx, db, arel.Nullable(p))
}

// SQLite loses the declared DATE/DATETIME/TIMESTAMP type when an expression
// such as MAX wraps a column. Adapt only destinations that expect a time.
func projectionDestinations(dest []any) []any {
	for i, d := range dest {
		switch v := d.(type) {
		case *time.Time:
			dest[i] = projectedTime{required: v}
		case **time.Time:
			dest[i] = projectedTime{optional: v}
		}
	}
	return dest
}

type projectedTime struct {
	required *time.Time
	optional **time.Time
}

func (d projectedTime) Scan(src any) error {
	if src == nil && d.optional != nil {
		*d.optional = nil
		return nil
	}
	if b, ok := src.([]byte); ok {
		src = string(b)
	}
	var t time.Time
	switch v := src.(type) {
	case time.Time:
		t = v
	case string:
		var err error
		for _, layout := range []string{time.DateTime, time.DateOnly, time.RFC3339Nano,
			"2006-01-02 15:04:05Z07:00", "2006-01-02T15:04:05", "2006-01-02 15:04", "2006-01-02T15:04",
			"2006-01-02 15:04:05 -0700 MST"} {
			t, err = time.Parse(layout, v)
			if err == nil {
				break
			}
		}
		if err != nil {
			return fmt.Errorf("sqlite: invalid date or timestamp %q", v)
		}
	default:
		return fmt.Errorf("sqlite: cannot scan %T into time.Time", src)
	}
	if d.optional != nil {
		*d.optional = &t
	} else {
		*d.required = t
	}
	return nil
}
