package arel

import (
	"errors"
	"math"
	"slices"
)

// Ordered reports whether this select has an explicit result order.
func (q Select[T]) Ordered() bool { return len(q.order) > 0 }

// DefaultOrder leaves DISTINCT ON alone. An inferred column can conflict
// with PostgreSQL's required ORDER BY prefix.
func (q Select[T]) DefaultOrder(order ...Order[T]) Select[T] {
	if q.Ordered() || len(q.distinctOn) > 0 {
		return q
	}
	return q.Order(order...)
}

func (q Select[T]) validBounds() bool {
	return (q.limit == nil || *q.limit >= 0) && (q.offset == nil || *q.offset >= 0)
}

// Slice selects up to count records within the current page at a zero-based
// index. Offset and limit on the source still bound the result.
func (q Select[T]) Slice(index, count int) (Select[T], error) {
	if index < 0 || count < 0 || !q.validBounds() {
		return Select[T]{}, errors.New("arel: negative slice bound")
	}
	if q.limit != nil {
		count = min(count, max(0, *q.limit-index))
	}
	if index > 0 && count > 0 {
		offset := 0
		if q.offset != nil {
			offset = *q.offset
		}
		if index > math.MaxInt-offset {
			return Select[T]{}, errors.New("arel: slice offset overflow")
		}
		q = q.Offset(index + offset)
	}
	return q.Limit(count), nil
}

// ReverseOrder flips each direction and its explicit NULL placement.
func (q Select[T]) ReverseOrder() (Select[T], error) {
	if !q.Ordered() {
		return Select[T]{}, errors.New("arel: cannot reverse an unordered select")
	}
	q.order = slices.Clone(q.order)
	for i := range q.order {
		o := &q.order[i]
		switch o.dir {
		case " ASC":
			o.dir = " DESC"
		case " DESC":
			o.dir = " ASC"
		default:
			return Select[T]{}, errors.New("arel: invalid order")
		}
		switch o.nulls {
		case " NULLS FIRST":
			o.nulls = " NULLS LAST"
		case " NULLS LAST":
			o.nulls = " NULLS FIRST"
		}
	}
	return q, nil
}

// ReversiblePage indicates whether reversing ORDER BY preserves membership.
// DISTINCT ON chooses a representative according to the original order.
func (q Select[T]) ReversiblePage() (bool, error) {
	if !q.validBounds() {
		return false, errors.New("arel: negative page bound")
	}
	return q.limit == nil && q.offset == nil && len(q.distinctOn) == 0, nil
}

// Grouped reports whether grouping or HAVING can combine or reject rows.
func (q Select[T]) Grouped() bool { return len(q.group) > 0 || len(q.having) > 0 }
