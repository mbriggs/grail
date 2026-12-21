package record

import (
	"context"
	"errors"

	"github.com/mbriggs/grail/arel"
)

// Command describes checked SQL that returns no rows.
type Command struct {
	SQL     string
	Dialect arel.Dialect
}

// Exec runs the command and discards its affected row count.
func (q Command) Exec(ctx context.Context, db DB, args ...any) error {
	_, err := q.ExecRows(ctx, db, args...)
	return err
}

// ExecRows runs the command and returns the number of affected rows.
func (q Command) ExecRows(ctx context.Context, db DB, args ...any) (int64, error) {
	if q.Dialect != db.Dialect() {
		return 0, ErrDialectMismatch
	}
	return db.Exec(ctx, q.SQL, args...)
}

// Query maps checked SQL columns into a result in projection order.
// Generated queries supply Snapshot only when returning a tracked model.
type Query[T any] struct {
	Dest     func(*T) []any
	Snapshot func(*T)
	SQL      string
	Dialect  arel.Dialect
}

func (q Query[T]) check(db DB) error {
	if q.Dialect != db.Dialect() {
		return ErrDialectMismatch
	}
	if q.Dest == nil {
		return errors.New("record: missing query destinations")
	}
	return nil
}

// One reads the first result. No match returns sql.ErrNoRows.
func (q Query[T]) One(ctx context.Context, db DB, args ...any) (T, error) {
	var result, zero T
	if err := q.check(db); err != nil {
		return zero, err
	}
	if err := ScanRow(ctx, db, q.SQL, args, q.Dest(&result)...); err != nil {
		return zero, err
	}
	if q.Snapshot != nil {
		q.Snapshot(&result)
	}
	return result, nil
}

// Each visits every result in order until the visitor returns an error.
func (q Query[T]) Each(ctx context.Context, db DB, visit func(T) error, args ...any) error {
	if err := q.check(db); err != nil {
		return err
	}
	if visit == nil {
		return errors.New("record: missing query visitor")
	}
	return VisitRows(ctx, db, q.SQL, args, func(row Scanner) error {
		var result T
		if err := row.Scan(q.Dest(&result)...); err != nil {
			return err
		}
		if q.Snapshot != nil {
			q.Snapshot(&result)
		}
		return visit(result)
	})
}

// Many returns all results or discards the partial list on failure.
func (q Query[T]) Many(ctx context.Context, db DB, args ...any) ([]T, error) {
	results := []T{}
	err := q.Each(ctx, db, func(result T) error { results = append(results, result); return nil }, args...)
	if err != nil {
		return nil, err
	}
	return results, nil
}
