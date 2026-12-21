package arel

import "github.com/mbriggs/grail/internal/sqlcore"

// CountOf counts non-NULL values. A page selects its rows before counting,
// except with HAVING, where the page applies to the single aggregate row.
// With Distinct the page consists of distinct values, including a possible NULL.
func CountOf[T, V any](src Scope[T], value Value[T, V]) Projection[int64] {
	return sqlcore.CountOf[T, V](src, value)
}

type aggregateColumn[T, V, S, A any] = sqlcore.AggregateColumn[T, V, S, A]

// Sum returns zero for empty or all-NULL input. For SQL NULL use n.Sum().
func Sum[T, V, S, A any, N aggregateColumn[T, V, S, A]](src Scope[T], n N) Projection[S] {
	return sqlcore.Sum[T, V, S, A, N](src, n)
}

// Average keeps the database's native average type and returns nil for NULL.
func Average[T, V, S, A any, N aggregateColumn[T, V, S, A]](src Scope[T], n N) Projection[*A] {
	return sqlcore.Average[T, V, S, A, N](src, n)
}

// Minimum and Maximum ignore NULLs and return nil if no values remain.
func Minimum[T, V any](src Scope[T], v interface{ Min() Expr[T, V] }) Projection[*V] {
	return sqlcore.Minimum[T, V](src, v)
}

func Maximum[T, V any](src Scope[T], v interface{ Max() Expr[T, V] }) Projection[*V] {
	return sqlcore.Maximum[T, V](src, v)
}
