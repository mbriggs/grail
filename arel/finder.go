package arel

import (
	"errors"
	"math"
	"slices"
)

// Ordered reports whether this select has an explicit result order.
func (q Select[T]) Ordered() bool { return len(q.core.order) > 0 }

// DefaultOrder leaves DISTINCT ON alone. An inferred column can conflict
// with PostgreSQL's required ORDER BY prefix.
func (q Select[T]) DefaultOrder(order ...Order[T]) Select[T] {
	if len(q.core.order) > 0 || len(q.core.distinctOn) > 0 {
		return q
	}
	return q.Order(order...)
}

// TailSource prepares a full-record query for Last and negative positions.
// Keep pagination and DISTINCT ON inside the original page. Its outer order
// can then be reversed without changing which rows belong to that page.
// Supply the generated primary key order, including any index collations.
func (q Select[T]) TailSource(primary ...Order[T]) Select[T] {
	explicit := q.Ordered()
	q = q.DefaultOrder(primary...)
	c := q.core
	if c.limit == nil && c.offset == nil && len(c.distinctOn) == 0 {
		return q
	}
	if len(primary) == 0 || !q.Ordered() || c.none || !c.validBounds() || c.lock != "" || c.from.function {
		return q
	}
	if explicit && !c.ordersByKey(unwrapOrders(primary)) {
		return q
	}
	page := Derived(q, "page")
	page.core.order = c.order
	return page
}

// Expressions can depend on joins, group state or volatile functions.
// Sorting a page again can also reshuffle ties without a complete key.
func (q selectCore) ordersByKey(key []orderCore) bool {
	for _, o := range q.order {
		if o.column == "" {
			return false
		}
	}
	for _, k := range key {
		if !slices.ContainsFunc(q.order, func(o orderCore) bool { return o.column == k.column }) {
			return false
		}
	}
	return true
}

//go:noinline
func (q selectCore) validBounds() bool {
	return (q.limit == nil || *q.limit >= 0) && (q.offset == nil || *q.offset >= 0)
}

//go:noinline
func (q selectCore) slice(index, count int) (selectCore, error) {
	if index < 0 || count < 0 || !q.validBounds() {
		return selectCore{}, errors.New("arel: negative slice bound")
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
			return selectCore{}, errors.New("arel: slice offset overflow")
		}
		off := index + offset
		q.offset = &off
	}
	q.limit = &count
	return q, nil
}

// Slice selects up to count records within the current page at a zero-based
// index. Offset and limit on the source still bound the result.
func (q Select[T]) Slice(index, count int) (Select[T], error) {
	core, err := q.core.slice(index, count)
	return Select[T]{core: core}, err
}

//go:noinline
func (q selectCore) reverseOrder() (selectCore, error) {
	if len(q.order) == 0 {
		return selectCore{}, errors.New("arel: cannot reverse an unordered select")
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
			return selectCore{}, errors.New("arel: invalid order")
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

// ReverseOrder flips each direction and its explicit NULL placement.
func (q Select[T]) ReverseOrder() (Select[T], error) {
	core, err := q.core.reverseOrder()
	return Select[T]{core: core}, err
}

//go:noinline
func (q selectCore) reversiblePage() (bool, error) {
	if !q.validBounds() {
		return false, errors.New("arel: negative page bound")
	}
	return q.limit == nil && q.offset == nil && len(q.distinctOn) == 0, nil
}

// ReversiblePage indicates whether reversing ORDER BY preserves membership.
// DISTINCT ON chooses a representative according to the original order.
func (q Select[T]) ReversiblePage() (bool, error) { return q.core.reversiblePage() }

// Grouped reports whether grouping or HAVING can combine or reject rows.
func (q Select[T]) Grouped() bool { return len(q.core.group) > 0 || len(q.core.having) > 0 }
