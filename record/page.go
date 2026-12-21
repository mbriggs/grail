package record

import (
	"context"
	"errors"
	"math"
	"slices"

	"github.com/mbriggs/grail/arel"
	"github.com/mbriggs/grail/internal/sqlcore"
)

// ordered respects explicit ordering, including expressions and joined fields.
func ordered[T any](q arel.Select[*T], schema *BatchSchema[T]) arel.Select[*T] {
	if sqlcore.HasOrder(q) || schema == nil {
		return q
	}
	return sqlcore.DefaultOrder(q, primaryOrder(schema)...)
}

func primaryOrder[T any](schema *BatchSchema[T]) []arel.Order[*T] {
	key := schema.Primary()
	var orders []arel.Order[*T]
	for j := range key.Columns {
		if j < len(key.Collations) && key.Collations[j] != "" {
			orders = append(orders, keyExpr[T](key, j).Asc())
		} else {
			orders = append(orders, arel.Column[*T, any](key.Columns[j]).Asc())
		}
	}
	return orders
}

// member checks identity after pagination, DISTINCT ON and grouping.
// An earlier predicate could change the surviving rows.
func member[T any](q arel.Select[*T], schema *BatchSchema[T], row *T) (arel.Select[*T], error) {
	key := schema.Primary()
	if len(key.Columns) == 0 {
		return q, errors.New("record: membership requires a primary key")
	}
	direct, err := sqlcore.ReversiblePage(q)
	if err != nil {
		return q, err
	}
	if (!direct || sqlcore.Grouped(q)) && !sqlcore.IsNone(q) && !sqlcore.LimitZero(q) {
		q = arel.Derived(q, "members")
	}
	values, err := schema.Identity(row)
	if err != nil {
		return q, err
	}
	for i, v := range values {
		q = q.Where(keyExpr[T](key, i).Eq(v))
	}
	return q, nil
}

var ErrTooManyRows = errors.New("record: expected exactly one row, found multiple")

func firstPointer[T any](rows []T, err, noRows error) (*T, error) {
	if err != nil {
		return nil, err
	}
	if len(rows) == 0 {
		return nil, noRows
	}
	return &rows[0], nil
}

type request struct {
	Index, Count int
	FromEnd      bool
	Sole         bool
}

// atIndex treats -1 as the last record, -2 as the penultimate record, and so on.
func atIndex(index int) request {
	if index < 0 {
		return request{Index: -(index + 1), Count: 1, FromEnd: true}
	}
	return request{Index: index, Count: 1}
}

// emptyError validates a scope before returning a known result without I/O.
// A compiler error takes precedence over the adapter's no-rows sentinel.
func emptyError[T any](q arel.Select[*T], d arel.Dialect, fallback error) error {
	if _, _, err := q.BuildFor(d); err != nil {
		return err
	}
	return fallback
}

// emptyUpdate checks the scope and SET list independently. A None relation
// can include pagination or joins that a live filtered write would reject.
// The placeholder target is only used to compile the assignments.
func emptyUpdate[T any](q arel.Select[*T], d arel.Dialect, fields []arel.Assignment[*T]) error {
	if err := emptyError(q, d, nil); err != nil {
		return err
	}
	_, _, err := arel.Update[*T]("", "_").Set(fields...).AllRows().BuildFor(d)
	return err
}

// fetch closes the adapter's cursor before issuing any preload queries.
func fetch[T any](ctx context.Context, db DB, q arel.Select[*T], schema *BatchSchema[T], loading loading[T], req request, d arel.Dialect, scan func(arel.Select[*T], func(T)) error) ([]T, error) {
	if req.FromEnd {
		q = sqlcore.TailSource(q, primaryOrder(schema)...)
	} else if !req.Sole {
		q = ordered(q, schema)
	}
	rows, err := readPage(q, req, d, scan)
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

// readPage streams the existing page when reversing it would change membership.
// Retain at most the requested suffix and never preallocate from an input size.
func readPage[T any](q arel.Select[*T], req request, d arel.Dialect, scan func(arel.Select[*T], func(T)) error) ([]T, error) {
	if req.Count < 0 || req.Index < 0 || req.Index > math.MaxInt-req.Count {
		return nil, errors.New("record: invalid finder bounds")
	}
	rows := []T{}
	if sqlcore.IsNone(q) || sqlcore.LimitZero(q) || req.Count == 0 {
		return rows, emptyError(q, d, nil)
	}
	if req.FromEnd && !sqlcore.HasOrder(q) {
		return nil, errors.New("record: last requires an order or primary key")
	}
	q, reverse, stream, err := finderPage(q, req)
	if err != nil {
		return nil, err
	}
	if sqlcore.LimitZero(q) {
		return rows, emptyError(q, d, nil)
	}
	return collectPage(q, req, reverse, stream, scan)
}
func collectPage[T any](q arel.Select[*T], req request, reverse, stream bool, scan func(arel.Select[*T], func(T)) error) ([]T, error) {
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

func finderPage[T any](q arel.Select[*T], req request) (arel.Select[*T], bool, bool, error) {
	reversible, err := sqlcore.ReversiblePage(q)
	if err != nil {
		return q, false, false, err
	}
	reverse := req.FromEnd && reversible
	stream := req.FromEnd && !reverse
	if reverse {
		q, err = sqlcore.ReverseOrder(q)
		if err != nil {
			return q, false, false, err
		}
	}
	if !stream {
		q, err = sqlcore.Slice(q, req.Index, req.Count)
		if err != nil {
			return q, false, false, err
		}
	}
	return q, reverse, stream, nil
}
