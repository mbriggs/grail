package sqlcore

import (
	"github.com/mbriggs/grail/arel"
	"github.com/mbriggs/grail/internal/sqlcore/ast"
)

// HasOrder reports whether this select has an explicit result order.
func HasOrder[T any](q arel.Select[T]) bool { return len(ast.Read(q).Order) > 0 }

// DefaultOrder leaves DISTINCT ON alone. An inferred column can conflict
// with PostgreSQL's required ORDER BY prefix.
func DefaultOrder[T any](q arel.Select[T], order ...arel.Order[T]) arel.Select[T] {
	if len(ast.Read(q).Order) > 0 || len(ast.Read(q).DistinctOn) > 0 {
		return q
	}
	return q.Order(order...)
}

// TailSource prepares a full-record query for Last and negative positions.
// Keep pagination and DISTINCT ON inside the original page. Its outer order
// can then be reversed without changing which rows belong to that page.
// Supply the generated primary key order, including any index collations.
func TailSource[T any](q arel.Select[T], primary ...arel.Order[T]) arel.Select[T] {
	explicit := HasOrder(q)
	q = DefaultOrder(q, primary...)
	c := ast.Read(q)
	if c.Limit == nil && c.Offset == nil && len(c.DistinctOn) == 0 {
		return q
	}
	if len(primary) == 0 || !HasOrder(q) || c.EmptyPage() || !c.ValidBounds() || c.Lock != "" || c.From.Function {
		return q
	}
	if explicit && !c.OrdersByKey(ast.ReadAll(primary)) {
		return q
	}
	page := ast.Read(arel.Derived(q, "page"))
	page.Order = c.Order
	return ast.Wrap[arel.Select[T]](page)
}

// Slice selects up to count records within the current page at a zero-based
// index. Offset and limit on the source still bound the result.
func Slice[T any](q arel.Select[T], index, count int) (arel.Select[T], error) {
	core, err := ast.Read(q).Slice(index, count)
	return ast.Wrap[arel.Select[T]](core), err
}

// ReverseOrder flips each direction and its explicit NULL placement.
func ReverseOrder[T any](q arel.Select[T]) (arel.Select[T], error) {
	core, err := ast.Read(q).ReverseOrder()
	return ast.Wrap[arel.Select[T]](core), err
}

// ReversiblePage indicates whether reversing ORDER BY preserves membership.
// DISTINCT ON chooses a representative according to the original order.
func ReversiblePage[T any](q arel.Select[T]) (bool, error) { return ast.Read(q).ReversiblePage() }

// Grouped reports whether grouping or HAVING can combine or reject rows.
func Grouped[T any](q arel.Select[T]) bool { return ast.Read(q).Grouped() }
