// Package sqlcore adapts typed Arel queries for record loading and writes.
package sqlcore

import (
	"slices"

	"github.com/mbriggs/grail/arel"
	"github.com/mbriggs/grail/internal/sqlcore/ast"
)

// IsNone reports an explicit None scope, independently of pagination.
func IsNone[T any](q arel.Select[T]) bool { return ast.Read(q).None }

// LimitZero reports whether the query explicitly requests no rows.
func LimitZero[T any](q arel.Select[T]) bool {
	return ast.Read(q).Limit != nil && *ast.Read(q).Limit == 0
}

// FirstQuery applies a one-row cap without widening LIMIT 0.
func FirstQuery[T any](q arel.Select[T]) arel.Select[T] {
	return ast.Wrap[arel.Select[T]](ast.Read(q).FirstQuery())
}

// ProjectRecord pins the full record columns for generated readers. Group
// counts can omit those columns while preserving explicit Project reports.
func ProjectRecord[T any](q arel.Select[T], columns []arel.Term[T]) arel.Select[T] {
	data := ast.Read(q.Project(columns...))
	data.FullRecord = !slices.ContainsFunc(data.Projects, func(n ast.Node) bool { return n == nil })
	return ast.Wrap[arel.Select[T]](data)
}
