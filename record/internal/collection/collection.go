// Package collection connects typed generated records to one shared
// implementation of the database operations for each adapter.
package collection

import (
	"context"

	"github.com/mbriggs/grail/arel"

	"github.com/mbriggs/grail/record/internal/batch"
)

// Collection is an immutable query on a generated record.
type Collection[T, D, E any] interface {
	arel.Scope[*T]
	definition() *Definition[T]
	Join(arel.Join[*T]) Collection[T, D, E]
	Where(...arel.Predicate[*T]) Collection[T, D, E]
	CreateWith(...arel.Assignment[*T]) Collection[T, D, E]
	Order(...arel.Order[*T]) Collection[T, D, E]
	Reorder(...arel.Order[*T]) Collection[T, D, E]
	Limit(int) Collection[T, D, E]
	Offset(int) Collection[T, D, E]
	None() Collection[T, D, E]
	Distinct() Collection[T, D, E]
	As(string) Collection[T, D, E]

	ForUpdate() Collection[T, D, E]
	ForNoKeyUpdate() Collection[T, D, E]
	ForKeyShare() Collection[T, D, E]
	ForShare() Collection[T, D, E]
	SkipLocked() Collection[T, D, E]
	NoWait() Collection[T, D, E]

	SQL() (string, []any, error)
	All(context.Context, D) ([]T, error)
	First(context.Context, D) (*T, error)
	Last(context.Context, D) (*T, error)
	Sole(context.Context, D) (*T, error)
	Take(context.Context, D) (*T, error)
	Count(context.Context, D) (int64, error)
	Exists(context.Context, D) (bool, error)
	InBatches(context.Context, D, batch.Options[T], func(Collection[T, D, E]) error) error
	FindEach(context.Context, D, batch.Options[T], func(*T) error) error
	FindInBatches(context.Context, D, batch.Options[T], func([]T) error) error
	UpdateAll(context.Context, E, ...arel.Assignment[*T]) (int64, error)
	DeleteAll(context.Context, E) (int64, error)
}

// Reader decodes All directly into a typed slice. The individual finders
// and batch walker use the adapter's existing *T scan and snapshot hooks.
type Reader[D, E any] interface {
	SQL() (string, []any, error)
	Scan(context.Context, D, func() []any) error
	First(context.Context, D) (*any, error)
	Last(context.Context, D) (*any, error)
	Sole(context.Context, D) (*any, error)
	Take(context.Context, D) (*any, error)
	Count(context.Context, D) (int64, error)
	Exists(context.Context, D) (bool, error)
	FindInBatches(context.Context, D, batch.Options[any], func([]any) error) error
	Pages(context.Context, D, batch.Options[any], func(arel.Select[*any]) error) error
	UpdateAll(context.Context, E, ...arel.Assignment[*any]) (int64, error)
	DeleteAll(context.Context, E) (int64, error)
}

type query[T, D, E any] struct {
	reader func(arel.Select[*any]) Reader[D, E]
	def    *Definition[T]
	stmt   arel.Select[*any]
}

func (q query[T, D, E]) definition() *Definition[T] { return q.def }

// Describe retains the typed scanner and key readers when a caller needs
// the adapter's full relation for a single collection.
func Describe[T, D, E any](scope Collection[T, D, E]) *Definition[T] {
	return scope.definition()
}

func (q query[T, D, E]) Scope() arel.Plan[*T] { return arel.Plan[*T](q.stmt) }
func (q query[T, D, E]) CreateWith(f ...arel.Assignment[*T]) Collection[T, D, E] {
	q.stmt = q.stmt.CreateWith(assignments(f)...)
	return q
}

func (q query[T, D, E]) Join(j arel.Join[*T]) Collection[T, D, E] {
	q.stmt = q.stmt.Join(arel.Join[*any](j))
	return q
}
func (q query[T, D, E]) Where(p ...arel.Predicate[*T]) Collection[T, D, E] {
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
func (q query[T, D, E]) Order(o ...arel.Order[*T]) Collection[T, D, E] {
	q.stmt = q.stmt.Order(orders(o)...)
	return q
}
func (q query[T, D, E]) Reorder(o ...arel.Order[*T]) Collection[T, D, E] {
	q.stmt = q.stmt.Reorder(orders(o)...)
	return q
}
func (q query[T, D, E]) Limit(n int) Collection[T, D, E]     { q.stmt = q.stmt.Limit(n); return q }
func (q query[T, D, E]) Offset(n int) Collection[T, D, E]    { q.stmt = q.stmt.Offset(n); return q }
func (q query[T, D, E]) None() Collection[T, D, E]           { q.stmt = q.stmt.None(); return q }
func (q query[T, D, E]) Distinct() Collection[T, D, E]       { q.stmt = q.stmt.Distinct(); return q }
func (q query[T, D, E]) As(alias string) Collection[T, D, E] { q.stmt = q.stmt.As(alias); return q }
func (q query[T, D, E]) ForNoKeyUpdate() Collection[T, D, E] {
	q.stmt = q.stmt.ForNoKeyUpdate()
	return q
}
func (q query[T, D, E]) ForUpdate() Collection[T, D, E]   { q.stmt = q.stmt.ForUpdate(); return q }
func (q query[T, D, E]) ForKeyShare() Collection[T, D, E] { q.stmt = q.stmt.ForKeyShare(); return q }
func (q query[T, D, E]) ForShare() Collection[T, D, E]    { q.stmt = q.stmt.ForShare(); return q }
func (q query[T, D, E]) SkipLocked() Collection[T, D, E]  { q.stmt = q.stmt.SkipLocked(); return q }
func (q query[T, D, E]) NoWait() Collection[T, D, E]      { q.stmt = q.stmt.NoWait(); return q }
func (q query[T, D, E]) SQL() (string, []any, error)      { return q.reader(q.stmt).SQL() }
func (q query[T, D, E]) All(ctx context.Context, db D) ([]T, error) {
	if !q.def.validColumns() {
		return nil, ErrDefinition
	}
	var invalid bool
	rows := []T{}
	err := q.reader(q.stmt).Scan(ctx, db, func() []any {
		var row T
		rows = append(rows, row)
		dest := q.def.Dest(&rows[len(rows)-1])
		invalid = invalid || len(dest) != len(q.def.Columns)
		return dest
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
func (q query[T, D, E]) Take(ctx context.Context, db D) (*T, error) {
	return pointer[T](q.reader(q.stmt).Take(ctx, db))
}
func (q query[T, D, E]) First(ctx context.Context, db D) (*T, error) {
	return pointer[T](q.reader(q.stmt).First(ctx, db))
}
func (q query[T, D, E]) Last(ctx context.Context, db D) (*T, error) {
	return pointer[T](q.reader(q.stmt).Last(ctx, db))
}
func (q query[T, D, E]) Sole(ctx context.Context, db D) (*T, error) {
	return pointer[T](q.reader(q.stmt).Sole(ctx, db))
}
func (q query[T, D, E]) Count(ctx context.Context, db D) (int64, error) {
	return q.reader(q.stmt).Count(ctx, db)
}
func (q query[T, D, E]) Exists(ctx context.Context, db D) (bool, error) {
	return q.reader(q.stmt).Exists(ctx, db)
}
func (q query[T, D, E]) UpdateAll(ctx context.Context, db E, f ...arel.Assignment[*T]) (int64, error) {
	return q.reader(q.stmt).UpdateAll(ctx, db, assignments(f)...)
}
func (q query[T, D, E]) DeleteAll(ctx context.Context, db E) (int64, error) {
	return q.reader(q.stmt).DeleteAll(ctx, db)
}
func (q query[T, D, E]) FindEach(ctx context.Context, db D, opts batch.Options[T], visit func(*T) error) error {
	return q.FindInBatches(ctx, db, opts, batch.Each(ctx, visit))
}
func bounds[T any](opts batch.Options[T]) batch.Options[any] {
	b := batch.Options[any]{Size: opts.Size, Order: orders(opts.Order), UseRanges: opts.UseRanges}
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

func (q query[T, D, E]) InBatches(ctx context.Context, db D, opts batch.Options[T], visit func(Collection[T, D, E]) error) error {
	if visit == nil {
		return q.reader(q.stmt).Pages(ctx, db, bounds(opts), nil)
	}
	return q.reader(q.stmt).Pages(ctx, db, bounds(opts), func(page arel.Select[*any]) error {
		q.stmt = page
		return visit(q)
	})
}

func (q query[T, D, E]) FindInBatches(ctx context.Context, db D, opts batch.Options[T], visit func([]T) error) error {
	b := bounds(opts)
	if visit == nil {
		return q.reader(q.stmt).FindInBatches(ctx, db, b, nil)
	}
	return q.reader(q.stmt).FindInBatches(ctx, db, b, func(items []any) error {
		return visit(values[T](items))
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
	return values[T](rows), nil
}

func values[T any](rows []any) []T {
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
