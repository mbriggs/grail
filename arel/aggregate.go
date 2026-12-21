package arel

import "github.com/mbriggs/grail/internal/sqlcore"

// Number is a numeric column. Its embedded [Ordered] provides comparisons
// and the [Column.Asc] and [Column.Desc] methods for sorting. For example,
// Products.InventoryCount.Desc() puts the largest count first.
//
// S and A are the result types of SUM and AVG. They can differ from
// the input type V. In PostgreSQL, SUM(integer) returns bigint.
type Number[T, V, S, A any] = sqlcore.Number[T, V, S, A]

func NumericColumn[T, V, S, A any](name string) Number[T, V, S, A] {
	return sqlcore.NumericColumn[T, V, S, A](name)
}

func Count[T any]() Expr[T, int64] { return sqlcore.Count[T]() }
