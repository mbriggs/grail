package record

import (
	"context"

	"github.com/mbriggs/grail/arel"
	"github.com/mbriggs/grail/internal/sqlcore"
)

// Collection is an immutable query on a generated record.
type Collection[T any] interface {
	arel.Scope[*T]
	definition() *Definition[T]
	Join(arel.Join[*T]) Collection[T]
	Where(...arel.Predicate[*T]) Collection[T]
	CreateWith(...arel.Assignment[*T]) Collection[T]
	Order(...arel.Order[*T]) Collection[T]
	Reorder(...arel.Order[*T]) Collection[T]
	Limit(int) Collection[T]
	Offset(int) Collection[T]
	None() Collection[T]
	Distinct() Collection[T]
	As(string) Collection[T]

	ForUpdate() Collection[T]
	ForNoKeyUpdate() Collection[T]
	ForKeyShare() Collection[T]
	ForShare() Collection[T]
	SkipLocked() Collection[T]
	NoWait() Collection[T]

	GroupBy(terms ...arel.Term[*T]) Relation[T]
	Having(predicates ...arel.Predicate[*T]) Relation[T]
	InOrderOf(order arel.ValueOrder[*T]) Relation[T]
	One(ctx context.Context, db DB) (bool, error)
	Many(ctx context.Context, db DB) (bool, error)
	DistinctOn(items ...arel.Term[*T]) Relation[T]
	LockOf(name string, more ...string) Relation[T]
	Preload(associations ...Preloader[T]) Relation[T]
	Excluding(rows ...T) Relation[T]
	ExcludingQuery(src arel.Scope[*T]) Relation[T]
	Contains(ctx context.Context, db DB, row T) (bool, error)
	FindMany(ctx context.Context, db DB, keys ...Key[T]) ([]T, error)
	FirstN(ctx context.Context, db DB, n int) ([]T, error)
	LastN(ctx context.Context, db DB, n int) ([]T, error)
	Nth(ctx context.Context, db DB, index int) (*T, error)
	ReadPage(ctx context.Context, db DB, number int64, size int) (RowPage[T], error)

	SQL() (string, []any, error)
	All(context.Context, DB) ([]T, error)
	First(context.Context, DB) (*T, error)
	Last(context.Context, DB) (*T, error)
	Sole(context.Context, DB) (*T, error)
	Take(context.Context, DB) (*T, error)
	Count(context.Context, DB) (int64, error)
	Exists(context.Context, DB) (bool, error)
	InBatches(context.Context, DB, BatchOptions[T], func(Collection[T]) error) error
	FindEach(context.Context, DB, BatchOptions[T], func(*T) error) error
	FindInBatches(context.Context, DB, BatchOptions[T], func([]T) error) error
	UpdateAll(context.Context, DB, ...arel.Assignment[*T]) (int64, error)
	DeleteAll(context.Context, DB) (int64, error)
}

type query[T any] struct {
	base *Relation[any]
	def  *Definition[T]
	stmt arel.Select[*any]
}

func (q query[T]) definition() *Definition[T] { return q.def }

func (q query[T]) relation() Relation[any] {
	r := *q.base
	r.query = q.stmt
	return r
}

func (q query[T]) Scope() arel.Plan[*T] { return arel.Plan[*T](q.stmt) }
func (q query[T]) CreateWith(f ...arel.Assignment[*T]) Collection[T] {
	q.stmt = q.stmt.CreateWith(assignments(f)...)
	return q
}

func (q query[T]) Join(j arel.Join[*T]) Collection[T] {
	q.stmt = q.stmt.Join(arel.Join[*any](j))
	return q
}
func (q query[T]) Where(p ...arel.Predicate[*T]) Collection[T] {
	q.stmt = q.stmt.Where(predicates(p)...)
	return q
}

func predicates[T any](p []arel.Predicate[*T]) []arel.Predicate[*any] {
	if p == nil {
		return nil
	}
	filters := make([]arel.Predicate[*any], len(p))
	for i, v := range p {
		filters[i] = arel.Predicate[*any](v)
	}
	return filters
}
func orders[T any](o []arel.Order[*T]) []arel.Order[*any] {
	out := make([]arel.Order[*any], len(o))
	for i, v := range o {
		out[i] = arel.Order[*any](v)
	}
	return out
}
func (q query[T]) Order(o ...arel.Order[*T]) Collection[T] {
	q.stmt = q.stmt.Order(orders(o)...)
	return q
}
func (q query[T]) Reorder(o ...arel.Order[*T]) Collection[T] {
	q.stmt = q.stmt.Reorder(orders(o)...)
	return q
}
func (q query[T]) Limit(n int) Collection[T]     { q.stmt = q.stmt.Limit(n); return q }
func (q query[T]) Offset(n int) Collection[T]    { q.stmt = q.stmt.Offset(n); return q }
func (q query[T]) None() Collection[T]           { q.stmt = q.stmt.None(); return q }
func (q query[T]) Distinct() Collection[T]       { q.stmt = q.stmt.Distinct(); return q }
func (q query[T]) As(alias string) Collection[T] { q.stmt = q.stmt.As(alias); return q }
func (q query[T]) ForNoKeyUpdate() Collection[T] {
	q.stmt = q.stmt.ForNoKeyUpdate()
	return q
}
func (q query[T]) ForUpdate() Collection[T]    { q.stmt = q.stmt.ForUpdate(); return q }
func (q query[T]) ForKeyShare() Collection[T]  { q.stmt = q.stmt.ForKeyShare(); return q }
func (q query[T]) ForShare() Collection[T]     { q.stmt = q.stmt.ForShare(); return q }
func (q query[T]) SkipLocked() Collection[T]   { q.stmt = q.stmt.SkipLocked(); return q }
func (q query[T]) NoWait() Collection[T]       { q.stmt = q.stmt.NoWait(); return q }
func (q query[T]) SQL() (string, []any, error) { return q.relation().SQL() }
func (q query[T]) All(ctx context.Context, db DB) ([]T, error) {
	if !q.def.validColumns() {
		return nil, ErrDefinition
	}
	var invalid bool
	rows := []T{}
	if db != nil && db.Dialect() != q.def.Dialect {
		return nil, ErrDialectMismatch
	}
	if sqlcore.IsNone(q.stmt) || sqlcore.LimitZero(q.stmt) {
		return []T{}, emptyError(q.stmt, q.def.Dialect, nil)
	}
	err := scanRows(ctx, db, q.stmt, func(scanner Scanner) error {
		var row T
		rows = append(rows, row)
		dest := q.def.Dest(&rows[len(rows)-1])
		invalid = invalid || len(dest) != len(q.def.Columns)
		return scanner.Scan(dest...)
	})
	if invalid {
		return nil, ErrDefinition
	}
	if err != nil {
		return nil, err
	}

	if q.def.Snapshot != nil {
		for i := range rows {
			q.def.Snapshot(&rows[i])
		}
	}
	return rows, nil
}
func (q query[T]) Take(ctx context.Context, db DB) (*T, error) {
	return pointer[T](q.relation().Take(ctx, db))
}
func (q query[T]) First(ctx context.Context, db DB) (*T, error) {
	return pointer[T](q.relation().First(ctx, db))
}
func (q query[T]) Last(ctx context.Context, db DB) (*T, error) {
	return pointer[T](q.relation().Last(ctx, db))
}
func (q query[T]) Sole(ctx context.Context, db DB) (*T, error) {
	return pointer[T](q.relation().Sole(ctx, db))
}
func (q query[T]) Count(ctx context.Context, db DB) (int64, error) {
	return q.relation().Count(ctx, db)
}
func (q query[T]) Exists(ctx context.Context, db DB) (bool, error) {
	return q.relation().Exists(ctx, db)
}
func (q query[T]) UpdateAll(ctx context.Context, db DB, f ...arel.Assignment[*T]) (int64, error) {
	return q.relation().UpdateAll(ctx, db, assignments(f)...)
}
func (q query[T]) DeleteAll(ctx context.Context, db DB) (int64, error) {
	return q.relation().DeleteAll(ctx, db)
}
func (q query[T]) FindEach(ctx context.Context, db DB, opts BatchOptions[T], visit func(*T) error) error {
	return q.FindInBatches(ctx, db, opts, each(ctx, visit))
}
func bounds[T any](opts BatchOptions[T]) BatchOptions[any] {
	b := BatchOptions[any]{Size: opts.Size, Order: orders(opts.Order), UseRanges: opts.UseRanges}
	if opts.Start != nil {
		var v any = opts.Start
		b.Start = &v
	}
	if opts.Finish != nil {
		var v any = opts.Finish
		b.Finish = &v
	}
	return b
}

func (q query[T]) InBatches(ctx context.Context, db DB, opts BatchOptions[T], visit func(Collection[T]) error) error {
	if visit == nil {
		return q.relation().InBatches(ctx, db, bounds(opts), nil)
	}
	return q.relation().InBatches(ctx, db, bounds(opts), func(page Relation[any]) error {
		q.stmt = page.query
		return visit(q)
	})
}

func (q query[T]) FindInBatches(ctx context.Context, db DB, opts BatchOptions[T], visit func([]T) error) error {
	b := bounds(opts)
	if visit == nil {
		return q.relation().FindInBatches(ctx, db, b, nil)
	}
	return q.relation().FindInBatches(ctx, db, b, func(items []any) error {
		return visit(collectionValues[T](items))
	})
}

func pointer[T any](v *any, err error) (*T, error) {
	if err != nil {
		return nil, err
	}
	return (*v).(*T), nil
}
func unpack[T any](rows []any, err error) ([]T, error) {
	if err != nil {
		return nil, err
	}
	return collectionValues[T](rows), nil
}

func collectionValues[T any](rows []any) []T {
	out := make([]T, len(rows))
	for i, v := range rows {
		out[i] = *v.(*T)
	}
	return out
}

func assignments[T any](fields []arel.Assignment[*T]) []arel.Assignment[*any] {
	if fields == nil {
		return nil
	}
	out := make([]arel.Assignment[*any], len(fields))
	for i, f := range fields {
		out[i] = arel.Assignment[*any](f)
	}
	return out
}

func (q query[T]) GroupBy(terms ...arel.Term[*T]) Relation[T] {
	return RelationOf(q).GroupBy(terms...)
}
func (q query[T]) Having(predicates ...arel.Predicate[*T]) Relation[T] {
	return RelationOf(q).Having(predicates...)
}
func (q query[T]) InOrderOf(order arel.ValueOrder[*T]) Relation[T] {
	return RelationOf(q).InOrderOf(order)
}
func (q query[T]) One(ctx context.Context, db DB) (bool, error) {
	return q.relation().One(ctx, db)
}
func (q query[T]) Many(ctx context.Context, db DB) (bool, error) {
	return q.relation().Many(ctx, db)
}
func (q query[T]) DistinctOn(items ...arel.Term[*T]) Relation[T] {
	return RelationOf(q).DistinctOn(items...)
}
func (q query[T]) LockOf(name string, more ...string) Relation[T] {
	return RelationOf(q).LockOf(name, more...)
}
func (q query[T]) Preload(associations ...Preloader[T]) Relation[T] {
	return RelationOf(q).Preload(associations...)
}
func (q query[T]) Excluding(rows ...T) Relation[T] {
	return RelationOf(q).Excluding(rows...)
}
func (q query[T]) ExcludingQuery(src arel.Scope[*T]) Relation[T] {
	return RelationOf(q).ExcludingQuery(src)
}
func (q query[T]) Contains(ctx context.Context, db DB, row T) (bool, error) {
	return RelationOf(q).Contains(ctx, db, row)
}
func (q query[T]) FirstN(ctx context.Context, db DB, n int) ([]T, error) {
	return RelationOf(q).FirstN(ctx, db, n)
}
func (q query[T]) LastN(ctx context.Context, db DB, n int) ([]T, error) {
	return RelationOf(q).LastN(ctx, db, n)
}
func (q query[T]) Nth(ctx context.Context, db DB, index int) (*T, error) {
	return pointer[T](q.relation().Nth(ctx, db, index))
}
func (q query[T]) ReadPage(ctx context.Context, db DB, number int64, size int) (RowPage[T], error) {
	return RelationOf(q).ReadPage(ctx, db, number, size)
}
func (q query[T]) FindMany(ctx context.Context, db DB, keys ...Key[T]) ([]T, error) {
	return RelationOf(q).FindMany(ctx, db, keys...)
}
