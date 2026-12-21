package sqlcore

import (
	"github.com/mbriggs/grail/arel"
	"github.com/mbriggs/grail/internal/sqlcore/ast"
)

// JoinOnAs names the derived table independently of its internal aliases.
func JoinOnAs[L, R any](q arel.Select[R], alias string, ps ...arel.Predicate[L]) arel.Join[L] {
	return ast.Wrap[arel.Join[L]](ast.JoinOnCore(ast.Read(q), alias, ast.ReadAll(ps)))
}

// OrderFrom qualifies an ordering against a joined source in another row scope.
func OrderFrom[T, R any](alias string, o arel.Order[R]) arel.Order[T] {
	return ast.Wrap[arel.Order[T]](ast.OrderFromCore(alias, ast.Read(o)))
}

// AllColumns projects the current source alongside other terms in a join.
func AllColumns[T any]() arel.Term[T] {
	return ast.Wrap[arel.Expr[T, any]](ast.Expression[any]{Write: (*ast.Compiler).AllColumns})
}
