package arel

import "github.com/mbriggs/grail/internal/sqlcore/ast"

// Glob matches a SQLite glob pattern. PostgreSQL rejects it at build time.
func (col Text[T]) Glob(pattern string) Predicate[T] {
	return col.compare(" GLOB ", ast.Value(pattern))
}
