package record

import "grail/arel"

// Keep generated records and application scopes source-compatible.
type Column[T, V any] = arel.Column[T, V]
type Ordered[T, V any] = arel.Ordered[T, V]
type Predicate[T any] = arel.Predicate[T]
type Order[T any] = arel.Order[T]
type Assignment[T any] = arel.Assignment[T]
type Argument = arel.Argument
