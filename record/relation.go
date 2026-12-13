// Package record composes typed PostgreSQL relations for generated models.
package record

import (
	"context"

	"grail/arel"
	"grail/record/internal/assoc"
	"grail/record/internal/batch"
	"grail/record/internal/finder"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
)

// DB is implemented by a pgx connection, pool or transaction.
type DB interface {
	Query(context.Context, string, ...any) (pgx.Rows, error)
}

// Relation executes an immutable arel query and maps its rows to T.
type Relation[T any] struct {
	batches *batch.Schema[T]
	query   arel.Select[T]
	loading assoc.Loading[T, DB]
}

func From[T any](schema, name string) Relation[T] {
	return Relation[T]{query: arel.From[T](schema, name)}
}
func Function[T any](schema, name string, args ...Argument) Relation[T] {
	return Relation[T]{query: arel.Function[T](schema, name, args...)}
}
func Arg(schema, name string, value any) Argument { return arel.Arg(schema, name, value) }

func (q Relation[T]) Query() arel.Select[T]       { return q.query }
func (q Relation[T]) SQL() (string, []any)        { return q.query.SQL() }
func (q Relation[T]) As(alias string) Relation[T] { q.query = q.query.As(alias); return q }

// CreateWith attaches creation attributes without changing the read query.
// Call with no fields to clear previous CreateWith assignments.
func (q Relation[T]) CreateWith(fields ...arel.Assignment[T]) Relation[T] {
	q.query = q.query.CreateWith(fields...)
	return q
}

// None returns a chainable empty scope. Later filters and limits keep it empty.
func (q Relation[T]) None() Relation[T] { q.query = q.query.None(); return q }

func (q Relation[T]) Where(p ...Predicate[T]) Relation[T] { q.query = q.query.Where(p...); return q }
func (q Relation[T]) Join(j arel.Join[T]) Relation[T]     { q.query = q.query.Join(j); return q }

// GroupBy groups full model rows. Include the primary key when grouping
// a collection join. Use SelectInto on Query for aggregate projections.
func (q Relation[T]) GroupBy(terms ...arel.Term[T]) Relation[T] {
	q.query = q.query.GroupBy(terms...)
	return q
}

// Having filters groups after aggregation.
func (q Relation[T]) Having(predicates ...arel.Predicate[T]) Relation[T] {
	q.query = q.query.Having(predicates...)
	return q
}

// InOrderOf appends a typed value order and its optional filter.
func (q Relation[T]) InOrderOf(order arel.ValueOrder[T]) Relation[T] {
	q.query = q.query.InOrderOf(order)
	return q
}

func (q Relation[T]) Order(o ...Order[T]) Relation[T] { q.query = q.query.Order(o...); return q }
func (q Relation[T]) Limit(n int) Relation[T]         { q.query = q.query.Limit(n); return q }
func (q Relation[T]) Offset(n int) Relation[T]        { q.query = q.query.Offset(n); return q }

// Scope applies reusable relation transformations in order.
func (q Relation[T]) Scope(scopes ...func(Relation[T]) Relation[T]) Relation[T] {
	for _, scope := range scopes {
		q = scope(q)
	}
	return q
}

func (q Relation[T]) All(ctx context.Context, db DB) ([]T, error) {
	if q.query.IsNone() {
		return []T{}, finder.EmptyError(q.query, arel.PostgreSQL, nil)
	}
	rows, err := Scan[T](ctx, db, q.query)
	if err != nil {
		return nil, err
	}
	if err := q.loading.Populate(ctx, db, rows); err != nil {
		return nil, err
	}
	return rows, nil
}

// TakePtr selects one row without adding an implicit order.
func (q Relation[T]) TakePtr(ctx context.Context, db DB) (*T, error) {
	if q.query.IsNone() {
		return nil, finder.EmptyError(q.query, arel.PostgreSQL, pgx.ErrNoRows)
	}
	sql, args, err := q.query.FirstQuery().Build()
	if err != nil {
		return nil, err
	}
	row, err := one[T](ctx, db, sql, args)
	if err != nil {
		return nil, err
	}
	if q.loading.Empty() {
		return &row, nil
	}
	rows := []T{row}
	if err := q.loading.Populate(ctx, db, rows); err != nil {
		return nil, err
	}
	return &rows[0], nil
}

func one[T any](ctx context.Context, db DB, sql string, args []any) (T, error) {
	rows, err := db.Query(ctx, sql, args...)
	if err != nil {
		var zero T
		return zero, err
	}
	return pgx.CollectExactlyOneRow(rows, pgx.RowToStructByName[T])
}

// Count honors limit and offset.
func (q Relation[T]) Count(ctx context.Context, db DB) (int64, error) {
	sql, args, err := q.query.BuildCount()
	if err != nil || q.query.IsNone() || q.query.LimitZero() {
		return 0, err
	}
	rows, err := db.Query(ctx, sql, args...)
	if err != nil {
		return 0, err
	}
	return pgx.CollectOneRow(rows, pgx.RowTo[int64])
}

// Execer is the subset of pgx used for statements without result rows.
type Execer interface {
	Exec(context.Context, string, ...any) (pgconn.CommandTag, error)
}

// Exec validates and executes a statement without collecting rows.
func Exec(ctx context.Context, db Execer, statement arel.Statement) (pgconn.CommandTag, error) {
	sql, args, err := statement.Build()
	if err != nil {
		return pgconn.CommandTag{}, err
	}
	return db.Exec(ctx, sql, args...)
}

// Scan decodes a custom projection or a mutation with RETURNING into R.
// Use aliases matching the fields or db tags on R.
func Scan[R any](ctx context.Context, db DB, statement arel.Statement) ([]R, error) {
	sql, args, err := statement.Build()
	if err != nil {
		return nil, err
	}
	rows, err := db.Query(ctx, sql, args...)
	if err != nil {
		return nil, err
	}
	return pgx.CollectRows(rows, pgx.RowToStructByName[R])
}
func scanOne[T any](ctx context.Context, db DB, statement arel.Statement) (T, error) {
	sql, args, err := statement.Build()
	if err != nil {
		var zero T
		return zero, err
	}
	return one[T](ctx, db, sql, args)
}

func (q Relation[T]) Distinct() Relation[T] { q.query = q.query.Distinct(); return q }
func (q Relation[T]) DistinctOn(items ...arel.Term[T]) Relation[T] {
	q.query = q.query.DistinctOn(items...)
	return q
}
func (q Relation[T]) ForUpdate() Relation[T]  { q.query = q.query.ForUpdate(); return q }
func (q Relation[T]) ForShare() Relation[T]   { q.query = q.query.ForShare(); return q }
func (q Relation[T]) NoWait() Relation[T]     { q.query = q.query.NoWait(); return q }
func (q Relation[T]) SkipLocked() Relation[T] { q.query = q.query.SkipLocked(); return q }

func (q Relation[T]) ForKeyShare() Relation[T]    { q.query = q.query.ForKeyShare(); return q }
func (q Relation[T]) ForNoKeyUpdate() Relation[T] { q.query = q.query.ForNoKeyUpdate(); return q }

// Exists checks for at least one result without loading records or associations.
func (q Relation[T]) Exists(ctx context.Context, db DB) (bool, error) {
	sql, args, err := q.query.BuildExists()
	if err != nil || q.query.IsNone() || q.query.LimitZero() {
		return false, err
	}
	rows, err := db.Query(ctx, sql, args...)
	if err != nil {
		return false, err
	}
	return pgx.CollectExactlyOneRow(rows, pgx.RowTo[bool])
}

// Empty reports whether the current page has no rows.
func (q Relation[T]) Empty(ctx context.Context, db DB) (bool, error) {
	found, err := q.Exists(ctx, db)
	return err == nil && !found, err
}

// One checks for exactly one result without loading records or associations.
func (q Relation[T]) One(ctx context.Context, db DB) (bool, error) {
	n, err := q.limitedCount(ctx, db)
	return err == nil && n == 1, err
}

// Many reports whether the current page contains at least two results.
func (q Relation[T]) Many(ctx context.Context, db DB) (bool, error) {
	n, err := q.limitedCount(ctx, db)
	return err == nil && n > 1, err
}

func (q Relation[T]) limitedCount(ctx context.Context, db DB) (int64, error) {
	if q.query.IsNone() || q.query.LimitZero() {
		return q.Count(ctx, db)
	}
	return Pick(ctx, db, arel.LimitedCount(q, 2))
}

func (q Relation[T]) Reorder(o ...Order[T]) Relation[T] { q.query = q.query.Reorder(o...); return q }

// UpdateAll performs a single filtered write. Callers own timestamps and validation.
func (q Relation[T]) UpdateAll(ctx context.Context, db Execer, fields ...Assignment[T]) (int64, error) {
	if q.query.IsNone() {
		return 0, finder.EmptyError(q.query, arel.PostgreSQL, nil)
	}
	scope, err := q.batches.WriteScope(q.query)
	if err != nil {
		return 0, err
	}
	stmt, err := scope.FilteredUpdate(fields...)
	if err != nil {
		return 0, err
	}
	tag, err := Exec(ctx, db, stmt)
	return tag.RowsAffected(), err
}

// DeleteAll requires WHERE or a primary-key group filtered by HAVING.
func (q Relation[T]) DeleteAll(ctx context.Context, db Execer) (int64, error) {
	if q.query.IsNone() {
		return 0, finder.EmptyError(q.query, arel.PostgreSQL, nil)
	}
	scope, err := q.batches.WriteScope(q.query)
	if err != nil {
		return 0, err
	}
	stmt, err := scope.FilteredDelete()
	if err != nil {
		return 0, err
	}
	tag, err := Exec(ctx, db, stmt)
	return tag.RowsAffected(), err
}

// Columns pins a generated row shape across additive schema changes.
func Columns[T any](names ...string) []arel.Term[T] {
	terms := make([]arel.Term[T], len(names))
	for i, name := range names {
		terms[i] = arel.Column[T, any](name)
	}
	return terms
}

// ProjectRecord binds a generated relation or set-returning function to its model.
func ProjectRecord[T any](q Relation[T], columns []arel.Term[T]) Relation[T] {
	q.query = q.query.Project(columns...)
	return q
}
