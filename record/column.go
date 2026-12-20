package record

import "github.com/mbriggs/grail/arel"

// Column names the value type T in record APIs. The underlying arel row tag
// is *T. Queries can be composed and executed without a row pointer.
type Column[T, V any] = arel.Column[*T, V]
type Ordered[T, V any] = arel.Ordered[*T, V]
type Predicate[T any] = arel.Predicate[*T]
type Order[T any] = arel.Order[*T]
type Assignment[T any] = arel.Assignment[*T]
type Argument = arel.Argument
