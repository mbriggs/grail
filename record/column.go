package record

import "github.com/mbriggs/grail/arel"

// Record APIs name the value type. The underlying arel row tag is *T.
// No row pointer is required to compose or execute a query.
type Column[T, V any] = arel.Column[*T, V]
type Ordered[T, V any] = arel.Ordered[*T, V]
type Predicate[T any] = arel.Predicate[*T]
type Order[T any] = arel.Order[*T]
type Assignment[T any] = arel.Assignment[*T]
type Argument = arel.Argument
