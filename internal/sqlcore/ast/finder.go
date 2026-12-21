package ast

import (
	"errors"
	"math"
	"slices"
)

// OrdersByKey checks that sorting a page preserves its key order.
// Expressions can depend on joins, group state or volatile functions.
// Sorting a page again can also reshuffle ties without a complete key.
func (q SelectCore) OrdersByKey(key []OrderCore) bool {
	for _, o := range q.Order {
		if o.Column == "" {
			return false
		}
	}
	for _, k := range key {
		if !slices.ContainsFunc(q.Order, func(o OrderCore) bool { return o.Column == k.Column }) {
			return false
		}
	}
	return true
}

//go:noinline
func (q SelectCore) ValidBounds() bool {
	return (q.Limit == nil || *q.Limit >= 0) && (q.Offset == nil || *q.Offset >= 0)
}

func (q SelectCore) Slice(index, count int) (SelectCore, error) {
	if index < 0 || count < 0 || !q.ValidBounds() {
		return SelectCore{}, errors.New("arel: negative slice bound")
	}
	if q.Limit != nil {
		count = min(count, max(0, *q.Limit-index))
	}
	if index > 0 && count > 0 {
		offset := 0
		if q.Offset != nil {
			offset = *q.Offset
		}
		if index > math.MaxInt-offset {
			return SelectCore{}, errors.New("arel: slice offset overflow")
		}
		off := index + offset
		q.Offset = &off
	}
	q.Limit = &count
	return q, nil
}

func (q SelectCore) ReverseOrder() (SelectCore, error) {
	if len(q.Order) == 0 {
		return SelectCore{}, errors.New("arel: cannot reverse an unordered select")
	}
	q.Order = slices.Clone(q.Order)
	for i := range q.Order {
		o := &q.Order[i]
		switch o.Dir {
		case " ASC":
			o.Dir = " DESC"
		case " DESC":
			o.Dir = " ASC"
		default:
			return SelectCore{}, errors.New("arel: invalid order")
		}
		switch o.Nulls {
		case " NULLS FIRST":
			o.Nulls = " NULLS LAST"
		case " NULLS LAST":
			o.Nulls = " NULLS FIRST"
		}
	}
	return q, nil
}

//go:noinline
func (q SelectCore) ReversiblePage() (bool, error) {
	if !q.ValidBounds() {
		return false, errors.New("arel: negative page bound")
	}
	return q.Limit == nil && q.Offset == nil && len(q.DistinctOn) == 0, nil
}
