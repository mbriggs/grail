package arel

import "github.com/mbriggs/grail/internal/sqlcore"

// ValueOrder ties an ordering to its row type after Values checks the field type.
type ValueOrder[T any] = sqlcore.ValueOrder[T]

// Priorities is an immutable list of ranks for one expression.
type Priorities[T, V any] = sqlcore.Priorities[T, V]

// Values starts a priority list with one rank per value, highest first.
func Values[T, V any](field Value[T, V], values ...V) Priorities[T, V] {
	return sqlcore.Values[T, V](field, values...)
}
