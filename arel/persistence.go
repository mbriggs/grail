package arel

import "github.com/mbriggs/grail/internal/sqlcore/ast"

// BuildExists retains DISTINCT, LIMIT and OFFSET.
func (q Select[T]) BuildExists() (string, []any, error) {
	return ast.Read(q).BuildExistsFor(PostgreSQL)
}

// BuildExistsFor compiles the existence check for the selected database.
func (q Select[T]) BuildExistsFor(d Dialect) (string, []any, error) {
	return ast.Read(q).BuildExistsFor(d)
}

func (q Select[T]) Reorder(orders ...Order[T]) Select[T] {
	q.edit().Order = ast.ReadAll(orders)
	return q
}

// EscapeLike quotes a literal for Like, including patterns on computed expressions.
func EscapeLike(value string) string { return ast.EscapeLike(value) }
