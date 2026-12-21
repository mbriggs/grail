package record

import (
	"context"
	"fmt"
	"slices"
	"time"

	"github.com/mbriggs/grail/arel"
	"github.com/mbriggs/grail/internal/sqlcore"
	engine "github.com/mbriggs/grail/record/internal/core"
)

// Relation executes a typed query with the model’s scan order and write policy.
type Relation[T any] struct {
	batches *engine.BatchSchema[T]
	dest    func(*T) []any
	loading engine.Loading[T, DB]
	columns []arel.Term[*T]
	query   arel.Select[*T]
	dialect arel.Dialect
}

func projected[T any](dialect arel.Dialect, q arel.Select[*T], names []string, dest func(*T) []any) Relation[T] {
	columns := Columns[T](names...)
	return Relation[T]{dialect: dialect, query: sqlcore.ProjectRecord(q, columns), columns: columns, dest: dest}
}

// WithSnapshot installs the generated revision capture for full rows.
func (q Relation[T]) WithSnapshot(capture func(*T)) Relation[T] {
	q.loading.Snapshot = capture
	return q
}

func (q Relation[T]) Scope() arel.Plan[*T]   { return q.query.Scope() }
func (q Relation[T]) Query() arel.Select[*T] { return q.query }

// SQL compiles the main database select without running it or its preloads.
func (q Relation[T]) SQL() (string, []any, error) { return q.query.BuildFor(q.dialect) }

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
	if db != nil && db.Dialect() != q.dialect {
		return zero, ErrDialectMismatch
	}
	var text string
	var args []any
	var err error
	switch s := stmt.(type) {
	case arel.Select[*T]:
		text, args, err = s.Project(q.columns...).BuildFor(q.dialect)
	case arel.Mutation[*T]:
		text, args, err = s.Returning(q.columns...).BuildFor(q.dialect)
	default:
		return zero, fmt.Errorf("unsupported database statement %T", stmt)
	}
	if err != nil {
		return zero, err
	}
	if err = ScanRow(ctx, db, text, args, q.dest(&row)...); err != nil {
		return zero, err
	}
	if q.loading.Snapshot != nil {
		q.loading.Snapshot(&row)
	}
	return row, nil
}

func (q Relation[T]) All(ctx context.Context, db DB) ([]T, error) {
	if db != nil && db.Dialect() != q.dialect {
		return nil, ErrDialectMismatch
	}
	if sqlcore.IsNone(q.query) || sqlcore.LimitZero(q.query) {
		return []T{}, engine.EmptyError(q.query, q.dialect, nil)
	}
	return q.collect(ctx, db, q.query, nil)
}

// A statement is a query or mutation that can be compiled for a selected dialect.
type statement interface {
	BuildFor(arel.Dialect) (string, []any, error)
}

// Scan decodes a custom projection or RETURNING clause in column order.
// dest supplies pointers to the fields of a fresh result for each row.
func Scan[R any](ctx context.Context, db DB, query statement, dest func(*R) []any) ([]R, error) {
	if dest == nil {
		return nil, fmt.Errorf("record: missing scan destinations")
	}
	return collect(ctx, db, query, dest, nil)
}

func (q Relation[T]) collect(ctx context.Context, db DB, query statement, extra []any) ([]T, error) {
	if db != nil && db.Dialect() != q.dialect {
		return nil, ErrDialectMismatch
	}
	result, err := collect(ctx, db, query, q.dest, extra)
	if err != nil {
		return nil, err
	}
	if err := q.loading.Populate(ctx, db, result); err != nil {
		return nil, err
	}
	return result, nil
}

func collect[T any](ctx context.Context, db DB, query statement, dest func(*T) []any, extra []any) ([]T, error) {
	result := []T{}
	err := scanEach(ctx, db, query, dest, extra, func(row T) { result = append(result, row) })
	if err != nil {
		return nil, err
	}
	return result, nil
}

func scanEach[T any](ctx context.Context, db DB, query statement, dest func(*T) []any, extra []any, emit func(T)) error {
	return scanRows(ctx, db, query, func(rows Scanner) error {
		var row T
		if err := rows.Scan(append(dest(&row), extra...)...); err != nil {
			return err
		}
		emit(row)
		return nil
	})
}

func scanRows(ctx context.Context, db DB, query statement, scan func(Scanner) error) error {
	text, args, err := query.BuildFor(projectionDialect(db))
	if err != nil {
		return err
	}
	return VisitRows(ctx, db, text, args, scan)
}

func (q Relation[T]) Count(ctx context.Context, db DB) (int64, error) {
	if db != nil && db.Dialect() != q.dialect {
		return 0, ErrDialectMismatch
	}
	text, args, err := q.query.BuildCountFor(q.dialect)
	if err != nil || sqlcore.IsNone(q.query) || sqlcore.LimitZero(q.query) {
		return 0, err
	}
	var n int64
	err = ScanRow(ctx, db, text, args, &n)
	return n, err
}

func (q Relation[T]) Exists(ctx context.Context, db DB) (bool, error) {
	if db != nil && db.Dialect() != q.dialect {
		return false, ErrDialectMismatch
	}
	text, args, err := q.query.BuildExistsFor(q.dialect)
	if err != nil || sqlcore.IsNone(q.query) || sqlcore.LimitZero(q.query) {
		return false, err
	}
	var ok bool
	err = ScanRow(ctx, db, text, args, &ok)
	return ok, err
}

// One checks for exactly one result without loading records or associations.
func (q Relation[T]) One(ctx context.Context, db DB) (bool, error) {
	if db != nil && db.Dialect() != q.dialect {
		return false, ErrDialectMismatch
	}
	n, err := Pick(ctx, db, sqlcore.LimitedCount(q, 2))
	return err == nil && n == 1, err
}

// Many reports whether the current page contains at least two results.
func (q Relation[T]) Many(ctx context.Context, db DB) (bool, error) {
	if db != nil && db.Dialect() != q.dialect {
		return false, ErrDialectMismatch
	}
	n, err := Pick(ctx, db, sqlcore.LimitedCount(q, 2))
	return err == nil && n > 1, err
}

func newStore[T any](schema, table string, keys, writable, timestamps []string, q Relation[T]) StoreFor[T, DB] {
	clock := sqlcore.CurrentTimestamp[*T, time.Time]()
	if q.dialect == arel.PostgreSQL {
		clock = sqlcore.ClockTimestamp[*T]()
	}
	store := engine.NewStoreFor(schema, table, keys, writable, timestamps, q.one, clock)
	if q.dialect == arel.PostgreSQL {
		store = store.WithConflictLock(func(db DB) bool { _, ok := db.(Tx); return ok })
	}
	return store.WithDialect(q.dialect).WithBatchSchema(q.batches).WithBulkScanner(func(ctx context.Context, db DB, m arel.Mutation[*T]) ([]T, error) {
		return q.collect(ctx, db, m.Returning(q.columns...), nil)
	})
}

func (q Relation[T]) Join(j arel.Join[*T]) Relation[T] { q.query = q.query.Join(j); return q }
func (q Relation[T]) As(name string) Relation[T]       { q.query = q.query.As(name); return q }

// UpdateAll applies only the supplied assignments to a filtered table.
func (q Relation[T]) UpdateAll(ctx context.Context, db DB, fields ...Assignment[T]) (int64, error) {
	if db != nil && db.Dialect() != q.dialect {
		return 0, ErrDialectMismatch
	}
	if sqlcore.IsNone(q.query) {
		return 0, engine.EmptyUpdate(q.query, q.dialect, fields)
	}
	scope, err := q.batches.WriteScope(q.query)
	if err != nil {
		return 0, err
	}
	stmt, err := sqlcore.FilteredUpdate(scope, fields...)
	if err != nil {
		return 0, err
	}
	return exec(ctx, db, stmt, sqlcore.LimitZero(q.query), q.dialect)
}

// DeleteAll requires a filtered table, including an InBatches page.
func (q Relation[T]) DeleteAll(ctx context.Context, db DB) (int64, error) {
	if db != nil && db.Dialect() != q.dialect {
		return 0, ErrDialectMismatch
	}
	if sqlcore.IsNone(q.query) {
		return 0, engine.EmptyError(q.query, q.dialect, nil)
	}
	scope, err := q.batches.WriteScope(q.query)
	if err != nil {
		return 0, err
	}
	stmt, err := sqlcore.FilteredDelete(scope)
	if err != nil {
		return 0, err
	}
	return exec(ctx, db, stmt, sqlcore.LimitZero(q.query), q.dialect)
}

// Exec executes a mutation without RETURNING and reports affected rows.
func Exec[T any](ctx context.Context, db DB, stmt arel.Mutation[*T]) (int64, error) {
	return exec(ctx, db, stmt, false, projectionDialect(db))
}

// A grouped write moves pagination into the key subquery. Validate the
// complete mutation even when the original page cannot select any rows.
func exec[T any](ctx context.Context, db DB, stmt arel.Mutation[*T], empty bool, dialect arel.Dialect) (int64, error) {
	text, args, err := stmt.BuildFor(dialect)
	if err != nil || empty {
		return 0, err
	}
	return db.Exec(ctx, text, args...)
}
func (q Relation[T]) ForUpdate() Relation[T]      { q.query = q.query.ForUpdate(); return q }
func (q Relation[T]) ForShare() Relation[T]       { q.query = q.query.ForShare(); return q }
func (q Relation[T]) NoWait() Relation[T]         { q.query = q.query.NoWait(); return q }
func (q Relation[T]) SkipLocked() Relation[T]     { q.query = q.query.SkipLocked(); return q }
func (q Relation[T]) ForKeyShare() Relation[T]    { q.query = q.query.ForKeyShare(); return q }
func (q Relation[T]) ForNoKeyUpdate() Relation[T] { q.query = q.query.ForNoKeyUpdate(); return q }

// Columns lists model fields in the order required by a full-row projection.
func Columns[T any](names ...string) []arel.Term[*T] {
	terms := make([]arel.Term[*T], len(names))
	for i, name := range names {
		terms[i] = arel.Column[*T, any](name)
	}
	return terms
}

// ProjectRecord changes the order of a complete model projection. Partial
// projections require their own result type and Scan destinations. Invalid
// column lists return an error when the query is compiled.
func ProjectRecord[T any](q Relation[T], columns []arel.Term[*T]) Relation[T] {
	if len(columns) != len(q.columns) {
		return q.Where(sqlcore.InvalidPredicate[*T](fmt.Errorf("record: incomplete model projection")))
	}
	positions := make(map[string]int, len(columns))
	for i, col := range q.columns {
		positions[col.(arel.Column[*T, any]).Name()] = i
	}
	order := make([]int, len(columns))
	for i, col := range columns {
		field, ok := col.(arel.Column[*T, any])
		if !ok {
			return q.Where(sqlcore.InvalidPredicate[*T](fmt.Errorf("record: expected model column")))
		}
		pos, ok := positions[field.Name()]
		if !ok {
			return q.Where(sqlcore.InvalidPredicate[*T](fmt.Errorf("record: unknown or duplicate model column")))
		}
		order[i] = pos
		delete(positions, field.Name())
	}
	original := q.dest
	q.dest = func(dst *T) []any {
		args := original(dst)
		reordered := make([]any, len(args))
		for i, pos := range order {
			reordered[i] = args[pos]
		}
		return reordered
	}
	q.columns = slices.Clone(columns)
	q.query = sqlcore.ProjectRecord(q.query, q.columns)
	return q
}

// DistinctOn selects the first row in each PostgreSQL group.
func (q Relation[T]) DistinctOn(items ...arel.Term[*T]) Relation[T] {
	q.query = q.query.DistinctOn(items...)
	return q
}

// LockOf limits row locks to the named PostgreSQL relations.
func (q Relation[T]) LockOf(name string, more ...string) Relation[T] {
	q.query = q.query.LockOf(name, more...)
	return q
}
