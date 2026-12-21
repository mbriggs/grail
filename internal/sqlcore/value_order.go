package sqlcore

import (
	"github.com/mbriggs/grail/arel"
	"github.com/mbriggs/grail/internal/sqlcore/ast"
)

// ValueOrderClauses separates predicates from sort keys so a through
// association can filter its middle table and sort the outer query.
func ValueOrderClauses[T any](order arel.ValueOrder[T]) ([]arel.Predicate[T], []arel.Order[T]) {
	q := ast.Read(arel.From[T]("", "").InOrderOf(order))
	return ast.WrapAll[arel.Predicate[T]](q.Filters), ast.WrapAll[arel.Order[T]](q.Order)
}
