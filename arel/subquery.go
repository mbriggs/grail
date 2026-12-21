package arel

import "github.com/mbriggs/grail/internal/sqlcore/ast"

func Derived[T any](src Scope[T], alias string) Select[T] {
	return ast.Wrap[Select[T]](ast.SelectCore{Alias: alias, Derived: scopeCore(src).AppendSQL})
}

func Exists[T, R any](src Scope[R]) Predicate[T] {
	return ast.Wrap[Predicate[T]](ast.ExistsPred(scopeCore(src)))
}

func Scalar[T, V any](p Projection[V]) Expr[T, V] {
	return ast.Wrap[Expr[T, V]](ast.Expression[V]{Write: ast.ScalarNode(ast.Read(p).Query), Literal: ast.Read(p).Literal})
}

func (col Column[T, V]) NotInQuery(p Projection[V]) Predicate[T] { return col.InQuery(p).Not() }
