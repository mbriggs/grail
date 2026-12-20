// Package sqlite executes generated relations using database/sql.
// Applications register their preferred SQLite driver.
package sqlite

import (
	"context"
	"database/sql"
	"fmt"
	"time"

	"github.com/mbriggs/grail/arel"
	"github.com/mbriggs/grail/internal/errtree"
	"github.com/mbriggs/grail/internal/sqlrow"
	"github.com/mbriggs/grail/record/core"
	"github.com/mbriggs/grail/record/internal/assoc"
	"github.com/mbriggs/grail/record/internal/batch"
	"github.com/mbriggs/grail/record/internal/finder"
)

type DB interface {
	QueryContext(context.Context, string, ...any) (*sql.Rows, error)
}

type Relation[T any] struct {
	batches *batch.Schema[T]
	dest    func(*T) []any
	loading assoc.Loading[T, DB]
	columns []arel.Term[*T]
	query   arel.Select[*T]
}

// From pins projection order to the generated scan destinations, including
// when a database gains a column before the next deployment.
func From[T any](schema, table string, names []string, dest func(*T) []any) Relation[T] {
	return projected(arel.From[*T](schema, table), names, dest)
}

// FromView uses the same scan order as From and rejects bulk writes.
func FromView[T any](schema, name string, names []string, dest func(*T) []any) Relation[T] {
	return projected(arel.FromView[*T](schema, name), names, dest)
}

func projected[T any](q arel.Select[*T], names []string, dest func(*T) []any) Relation[T] {
	columns := make([]arel.Term[*T], len(names))
	for i, name := range names {
		columns[i] = arel.ColumnTerm[*T](name)
	}
	return Relation[T]{query: q.ProjectRecord(columns), columns: columns, dest: dest}
}

// WithSnapshot installs the generated revision capture for full rows.
func (q Relation[T]) WithSnapshot(capture func(*T)) Relation[T] {
	q.loading.Snapshot = capture
	return q
}

func (q Relation[T]) Scope() arel.Plan[*T]   { return q.query.Scope() }
func (q Relation[T]) Query() arel.Select[*T] { return q.query }

// SQL compiles the main SQLite select without running it or its preloads.
func (q Relation[T]) SQL() (string, []any, error) { return q.query.BuildFor(arel.SQLite) }

// CreateWith attaches creation attributes without changing the read query.
// Call with no fields to clear previous CreateWith assignments.
func (q Relation[T]) CreateWith(fields ...arel.Assignment[*T]) Relation[T] {
	q.query = q.query.CreateWith(fields...)
	return q
}

// None returns a chainable empty scope. Later filters and limits keep it empty.
func (q Relation[T]) None() Relation[T] { q.query = q.query.None(); return q }

func (q Relation[T]) Where(p ...arel.Predicate[*T]) Relation[T] {
	q.query = q.query.Where(p...)
	return q
}

// GroupBy groups full model rows. Include the primary key when grouping
// a collection join. Use SelectInto on Query for aggregate projections.
func (q Relation[T]) GroupBy(terms ...arel.Term[*T]) Relation[T] {
	q.query = q.query.GroupBy(terms...)
	return q
}

// Having filters groups after aggregation.
func (q Relation[T]) Having(predicates ...arel.Predicate[*T]) Relation[T] {
	q.query = q.query.Having(predicates...)
	return q
}

// InOrderOf appends a typed value order and its optional filter.
func (q Relation[T]) InOrderOf(order arel.ValueOrder[*T]) Relation[T] {
	q.query = q.query.InOrderOf(order)
	return q
}

func (q Relation[T]) Order(o ...arel.Order[*T]) Relation[T] { q.query = q.query.Order(o...); return q }
func (q Relation[T]) Reorder(o ...arel.Order[*T]) Relation[T] {
	q.query = q.query.Reorder(o...)
	return q
}
func (q Relation[T]) Limit(n int) Relation[T]  { q.query = q.query.Limit(n); return q }
func (q Relation[T]) Offset(n int) Relation[T] { q.query = q.query.Offset(n); return q }
func (q Relation[T]) Distinct() Relation[T]    { q.query = q.query.Distinct(); return q }

func (q Relation[T]) one(ctx context.Context, db DB, stmt arel.Statement) (T, error) {
	var zero, row T
	var text string
	var args []any
	var err error
	switch s := stmt.(type) {
	case arel.Select[*T]:
		text, args, err = s.Project(q.columns...).BuildFor(arel.SQLite)
	case arel.Mutation[*T]:
		text, args, err = s.Returning(q.columns...).BuildFor(arel.SQLite)
	default:
		return zero, fmt.Errorf("unsupported SQLite statement %T", stmt)
	}
	if err != nil {
		return zero, err
	}
	if err = sqlrow.Scan(ctx, db, text, args, scanDestinations(q.dest(&row))...); err != nil {
		return zero, err
	}
	if q.loading.Snapshot != nil {
		q.loading.Snapshot(&row)
	}
	return row, nil
}

func (q Relation[T]) All(ctx context.Context, db DB) ([]T, error) {
	if q.query.IsNone() || q.query.LimitZero() {
		return []T{}, finder.EmptyError(q.query, arel.SQLite, nil)
	}
	return q.collect(ctx, db, q.query, nil)
}

// Statement is a query or mutation that can be compiled for SQLite.
type Statement interface {
	BuildFor(arel.Dialect) (string, []any, error)
}

// Scan decodes a custom projection or RETURNING clause in column order.
// dest supplies pointers to the fields of a fresh result for each row.
func Scan[R any](ctx context.Context, db DB, query Statement, dest func(*R) []any) ([]R, error) {
	if dest == nil {
		return nil, fmt.Errorf("sqlite: missing scan destinations")
	}
	return collect(ctx, db, query, dest, nil)
}

func (q Relation[T]) collect(ctx context.Context, db DB, query Statement, extra []any) ([]T, error) {
	result, err := collect(ctx, db, query, q.dest, extra)
	if err != nil {
		return nil, err
	}
	if err := q.loading.Populate(ctx, db, result); err != nil {
		return nil, err
	}
	return result, nil
}

func collect[T any](ctx context.Context, db DB, query Statement, dest func(*T) []any, extra []any) ([]T, error) {
	result := []T{}
	err := scanEach(ctx, db, query, dest, extra, func(row T) { result = append(result, row) })
	if err != nil {
		return nil, err
	}
	return result, nil
}

func scanEach[T any](ctx context.Context, db DB, query Statement, dest func(*T) []any, extra []any, emit func(T)) error {
	return scanRows(ctx, db, query, func(rows *sql.Rows) error {
		var row T
		if err := rows.Scan(append(scanDestinations(dest(&row)), extra...)...); err != nil {
			return err
		}
		emit(row)
		return nil
	})
}

func scanRows(ctx context.Context, db DB, query Statement, scan func(*sql.Rows) error) (failure error) {
	text, args, err := query.BuildFor(arel.SQLite)
	if err != nil {
		return err
	}
	rows, err := db.QueryContext(ctx, text, args...)
	if err != nil {
		return err
	}
	defer func() { errtree.Append(&failure, rows.Close()) }()
	for rows.Next() {
		if err = scan(rows); err != nil {
			return err
		}
	}
	if err = rows.Err(); err != nil {
		return err
	}
	return nil
}

func (q Relation[T]) Count(ctx context.Context, db DB) (int64, error) {
	text, args, err := q.query.BuildCountFor(arel.SQLite)
	if err != nil || q.query.IsNone() || q.query.LimitZero() {
		return 0, err
	}
	var n int64
	err = sqlrow.Scan(ctx, db, text, args, &n)
	return n, err
}

func (q Relation[T]) Exists(ctx context.Context, db DB) (bool, error) {
	text, args, err := q.query.BuildExistsFor(arel.SQLite)
	if err != nil || q.query.IsNone() || q.query.LimitZero() {
		return false, err
	}
	var ok bool
	err = sqlrow.Scan(ctx, db, text, args, &ok)
	return ok, err
}

// One checks for exactly one result without loading records or associations.
func (q Relation[T]) One(ctx context.Context, db DB) (bool, error) {
	n, err := Pick(ctx, db, arel.LimitedCount(q, 2))
	return err == nil && n == 1, err
}

// Many reports whether the current page contains at least two results.
func (q Relation[T]) Many(ctx context.Context, db DB) (bool, error) {
	n, err := Pick(ctx, db, arel.LimitedCount(q, 2))
	return err == nil && n > 1, err
}

func NewStore[T any](schema, table string, keys, writable, timestamps []string, q Relation[T]) core.StoreFor[T, DB] {
	store := core.NewStoreFor(schema, table, keys, writable, timestamps, q.one, arel.CurrentTimestamp[*T, time.Time]())
	return store.WithDialect(arel.SQLite).WithBatchSchema(q.batches).WithBulkScanner(func(ctx context.Context, db DB, m arel.Mutation[*T]) ([]T, error) {
		return q.collect(ctx, db, m.Returning(q.columns...), nil)
	})
}

func (q Relation[T]) Join(j arel.Join[*T]) Relation[T] { q.query = q.query.Join(j); return q }
func (q Relation[T]) As(name string) Relation[T]       { q.query = q.query.As(name); return q }

// UpdateAll applies only the supplied assignments to a filtered table.
func (q Relation[T]) UpdateAll(ctx context.Context, db Execer, fields ...core.Assignment[T]) (int64, error) {
	if q.query.IsNone() {
		return 0, finder.EmptyUpdate(q.query, arel.SQLite, fields)
	}
	scope, err := q.batches.WriteScope(q.query)
	if err != nil {
		return 0, err
	}
	stmt, err := scope.FilteredUpdate(fields...)
	if err != nil {
		return 0, err
	}
	return exec(ctx, db, stmt, q.query.LimitZero())
}

// DeleteAll requires a filtered table, including an InBatches page.
func (q Relation[T]) DeleteAll(ctx context.Context, db Execer) (int64, error) {
	if q.query.IsNone() {
		return 0, finder.EmptyError(q.query, arel.SQLite, nil)
	}
	scope, err := q.batches.WriteScope(q.query)
	if err != nil {
		return 0, err
	}
	stmt, err := scope.FilteredDelete()
	if err != nil {
		return 0, err
	}
	return exec(ctx, db, stmt, q.query.LimitZero())
}

// Exec executes a mutation without RETURNING and reports affected rows.
func Exec[T any](ctx context.Context, db Execer, stmt arel.Mutation[*T]) (int64, error) {
	return exec(ctx, db, stmt, false)
}

// A grouped write moves pagination into the key subquery. Validate the
// complete mutation even when the original page cannot select any rows.
func exec[T any](ctx context.Context, db Execer, stmt arel.Mutation[*T], empty bool) (int64, error) {
	text, args, err := stmt.BuildFor(arel.SQLite)
	if err != nil || empty {
		return 0, err
	}
	result, err := db.ExecContext(ctx, text, args...)
	if err != nil {
		return 0, err
	}
	return result.RowsAffected()
}
