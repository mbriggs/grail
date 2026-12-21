package arel

import "github.com/mbriggs/grail/internal/sqlcore"

// EqAny compares a scalar column to a single PostgreSQL array parameter.
// Nil and empty slices match no rows. The driver must support the array
// type inferred from the column. The slice is copied, its elements are not.
func EqAny[T, V any](col Field[T, V], values []V) Predicate[T] {
	return sqlcore.EqAny[T, V](col, values)
}

type JSONB[T, V any] = sqlcore.JSONB[T, V]

// Range keeps the element type separate from the range itself.
type Range[T, V, B any] = sqlcore.Range[T, V, B]

type TSVector[T, V any] = sqlcore.TSVector[T, V]

// Interval supports PostgreSQL duration aggregates without the
// interval-by-interval multiplication and division implied by Number.
type Interval[T, V any] = sqlcore.Interval[T, V]
