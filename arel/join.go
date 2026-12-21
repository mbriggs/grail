package arel

import (
	"slices"

	"github.com/mbriggs/grail/internal/sqlcore/ast"
)

// Join defaults to an inner join. Right-side queries keep their filters and limits.
type Join[T any] ast.Handle[ast.JoinCore]

func (j Join[T]) Left() Join[T] { j.edit().Kind = " LEFT JOIN "; return j }

func (j Join[T]) And(ps ...Predicate[T]) Join[T] {
	j.edit().Conditions = append(slices.Clip(ast.Read(j).Conditions), ast.ReadAll(ps)...)
	return j
}

// JoinOn accepts arbitrary predicates scoped to the left source. Use Ref to
// address projected columns on the right. Empty conditions mean ON TRUE.
func JoinOn[L, R any](right Scope[R], ps ...Predicate[L]) Join[L] {
	q := Query(right)
	return joinOnAs(q, ast.Read(q).Qualifier(), ps...)
}

// joinOnAs names the derived table independently of its internal aliases.
func joinOnAs[L, R any](q Select[R], alias string, ps ...Predicate[L]) Join[L] {
	return ast.Wrap[Join[L]](ast.JoinOnCore(ast.Read(q), alias, ast.ReadAll(ps)))
}

func On[L, R, V any](left Field[L, V], right Scope[R], key Field[R, V]) Join[L] {
	q := Query(right)
	return JoinOn(q, expression[L, V](field(left)).EqExpr(Ref[L](ast.Read(q).Qualifier(), key)))
}

func (x *Join[T]) edit() *ast.JoinCore { return (*ast.Handle[ast.JoinCore])(x).Edit() }
