// Package finder selects records before preloading so inverse pointers refer
// to their final positions and rejected candidates never issue preload queries.
package finder

import (
	"context"
	"errors"
	"math"
	"slices"

	"github.com/mbriggs/grail/arel"
	"github.com/mbriggs/grail/record/internal/assoc"
	"github.com/mbriggs/grail/record/internal/batch"
)

// Ordered respects explicit ordering, including expressions and joined fields.
func Ordered[T any](q arel.Select[*T], schema *batch.Schema[T]) arel.Select[*T] {
	if q.Ordered() || schema == nil {
		return q
	}
	return q.DefaultOrder(primaryOrder(schema)...)
}

func primaryOrder[T any](schema *batch.Schema[T]) []arel.Order[*T] {
	key := schema.Primary()
	var orders []arel.Order[*T]
	for j := range key.Columns {
		if j < len(key.Collations) && key.Collations[j] != "" {
			orders = append(orders, batch.KeyExpr[T](key, j).Asc())
		} else {
			orders = append(orders, arel.ColumnAsc[*T](key.Columns[j]))
		}
	}
	return orders
}

// Member checks identity after pagination, DISTINCT ON and grouping.
// An earlier predicate could change the surviving rows.
func Member[T any](q arel.Select[*T], schema *batch.Schema[T], row *T) (arel.Select[*T], error) {
	key := schema.Primary()
	if len(key.Columns) == 0 {
		return q, errors.New("record: membership requires a primary key")
	}
	direct, err := q.ReversiblePage()
	if err != nil {
		return q, err
	}
	if (!direct || q.Grouped()) && !q.IsNone() && !q.LimitZero() {
		q = arel.Derived(q, "members")
	}
	values, err := schema.Identity(row)
	if err != nil {
		return q, err
	}
	for i, v := range values {
		q = q.Where(batch.KeyExpr[T](key, i).Eq(v))
	}
	return q, nil
}

var ErrTooManyRows = errors.New("record: expected exactly one row, found multiple")

func Pointer[T any](rows []T, err, noRows error) (*T, error) {
	if err != nil {
		return nil, err
	}
	if len(rows) == 0 {
		return nil, noRows
	}
	return &rows[0], nil
}

type Request struct {
	Index, Count int
	FromEnd      bool
	Sole         bool
}

// At treats -1 as the last record, -2 as the penultimate record, and so on.
func At(index int) Request {
	if index < 0 {
		return Request{Index: -(index + 1), Count: 1, FromEnd: true}
	}
	return Request{Index: index, Count: 1}
}

// EmptyError validates a scope before returning a known result without I/O.
// A compiler error takes precedence over the adapter's no-rows sentinel.
func EmptyError[T any](q arel.Select[*T], d arel.Dialect, fallback error) error {
	if _, _, err := q.BuildFor(d); err != nil {
		return err
	}
	return fallback
}

// EmptyUpdate checks the scope and SET list independently. A None relation
// can include pagination or joins that a live filtered write would reject.
// The placeholder target is only used to compile the assignments.
func EmptyUpdate[T any](q arel.Select[*T], d arel.Dialect, fields []arel.Assignment[*T]) error {
	if err := EmptyError(q, d, nil); err != nil {
		return err
	}
	_, _, err := arel.Update[*T]("", "_").Set(fields...).AllRows().BuildFor(d)
	return err
}

// Fetch closes the adapter's cursor before issuing any preload queries.
func Fetch[T, D any](ctx context.Context, db D, q arel.Select[*T], schema *batch.Schema[T], loading assoc.Loading[T, D], req Request, d arel.Dialect, scan func(arel.Select[*T], func(T)) error) ([]T, error) {
	if req.FromEnd {
		q = q.TailSource(primaryOrder(schema)...)
	} else if !req.Sole {
		q = Ordered(q, schema)
	}
	rows, err := Read(q, req, d, scan)
	if err != nil {
		return nil, err
	}
	if len(rows) > 0 {
		if err := loading.Populate(ctx, db, rows); err != nil {
			return nil, err
		}
	}
	return rows, nil
}

// Read streams the existing page when reversing it would change membership.
// Retain at most the requested suffix and never preallocate from an input size.
func Read[T any](q arel.Select[*T], req Request, d arel.Dialect, scan func(arel.Select[*T], func(T)) error) ([]T, error) {
	if req.Count < 0 || req.Index < 0 || req.Index > math.MaxInt-req.Count {
		return nil, errors.New("record: invalid finder bounds")
	}
	rows := []T{}
	if q.IsNone() || q.LimitZero() || req.Count == 0 {
		return rows, EmptyError(q, d, nil)
	}
	if req.FromEnd && !q.Ordered() {
		return nil, errors.New("record: last requires an order or primary key")
	}
	q, reverse, stream, err := finderPage(q, req)
	if err != nil {
		return nil, err
	}
	if q.LimitZero() {
		return rows, EmptyError(q, d, nil)
	}
	return collectPage(q, req, reverse, stream, scan)
}
func collectPage[T any](q arel.Select[*T], req Request, reverse, stream bool, scan func(arel.Select[*T], func(T)) error) ([]T, error) {
	rows := []T{}
	width := req.Index + req.Count
	next := 0
	err := scan(q, func(row T) {
		if stream && len(rows) == width {
			rows[next] = row
			next = (next + 1) % width
		} else {
			rows = append(rows, row)
		}
	})
	if err != nil {
		return nil, err
	}
	if req.Sole && len(rows) > 1 {
		return nil, ErrTooManyRows
	}
	if reverse {
		slices.Reverse(rows)
	}
	if stream {
		if next != 0 {
			slices.Reverse(rows[:next])
			slices.Reverse(rows[next:])
			slices.Reverse(rows)
		}
		end := max(0, len(rows)-req.Index)
		clear(rows[end:])
		rows = rows[:end]
	}
	return rows, nil
}

func finderPage[T any](q arel.Select[*T], req Request) (arel.Select[*T], bool, bool, error) {
	reversible, err := q.ReversiblePage()
	if err != nil {
		return q, false, false, err
	}
	reverse := req.FromEnd && reversible
	stream := req.FromEnd && !reverse
	if reverse {
		q, err = q.ReverseOrder()
		if err != nil {
			return q, false, false, err
		}
	}
	if !stream {
		q, err = q.Slice(req.Index, req.Count)
		if err != nil {
			return q, false, false, err
		}
	}
	return q, reverse, stream, nil
}
