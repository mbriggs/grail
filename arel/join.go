package arel

import "github.com/mbriggs/grail/internal/sqlcore"

// Join defaults to an inner join. Right-side queries keep their filters and limits.
type Join[T any] = sqlcore.Join[T]

// JoinOn accepts arbitrary predicates scoped to the left source. Use Ref to
// address projected columns on the right. Empty conditions mean ON TRUE.
func JoinOn[L, R any](right Scope[R], ps ...Predicate[L]) Join[L] {
	return sqlcore.JoinOn[L, R](right, ps...)
}

func On[L, R, V any](left Field[L, V], right Scope[R], key Field[R, V]) Join[L] {
	return sqlcore.On[L, R, V](left, right, key)
}
