package arel

import "github.com/mbriggs/grail/internal/sqlcore"

// Term is an expression in the current row scope. Project can mix value types.
type Term[T any] = sqlcore.Term[T]

// Value preserves the result type through composition.
type Value[T, V any] = sqlcore.Value[T, V]

type Expr[T, V any] = sqlcore.Expr[T, V]

// Ref makes an explicitly qualified reference in another row scope, for
// example a joined column or the outer column of a correlated subquery.
func Ref[T, R, V any](alias string, f Field[R, V]) Expr[T, V] { return sqlcore.Ref[T, R, V](alias, f) }

// Bind adds a typed parameter for use outside column comparisons. CASE and
// standalone projections otherwise infer text for unknown parameters.
func Bind[T, V any](v V) Expr[T, V] { return sqlcore.Bind[T, V](v) }

// Raw interleaves trusted SQL fragments and bind parameters. Supply one more
// fragment than values. SQL text is never searched for placeholder characters.
func Raw[T, V any](parts []string, args ...any) Expr[T, V] { return sqlcore.Raw[T, V](parts, args...) }
