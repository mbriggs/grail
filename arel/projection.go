package arel

import "github.com/mbriggs/grail/internal/sqlcore"

// Selection describes the projected SQL and the corresponding scan targets.
// Only a single-column Projection can also be used in Scalar and InQuery.
type Selection[R any] = sqlcore.Selection[R]

// Projection selects one column or expression, preserving its result type.
type Projection[V any] = sqlcore.Projection[V]

// Output pairs a source expression with a field of the destination row.
type Output[T, R any] = sqlcore.Output[T, R]

// Into binds an expression to a field of the same Go type.
func Into[T, R, V any](v Value[T, V], field func(*R) *V) Output[T, R] {
	return sqlcore.Into[T, R, V](v, field)
}

// IntoNull preserves a nullable result in a pointer field.
func IntoNull[T, R, V any](v Value[T, V], field func(*R) **V) Output[T, R] {
	return sqlcore.IntoNull[T, R, V](v, field)
}

// RowProjection scans a list of expressions in declaration order.
type RowProjection[R any] = sqlcore.RowProjection[R]

// SelectInto replaces the source's select list. Field accessors should return
// pointers into the supplied row and may be called concurrently.
func SelectInto[T, R any](src Scope[T], first Output[T, R], rest ...Output[T, R]) RowProjection[R] {
	return sqlcore.SelectInto[T, R](src, first, rest...)
}
