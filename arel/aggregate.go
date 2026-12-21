package arel

import "github.com/mbriggs/grail/internal/sqlcore/ast"

// Number is a numeric column. Its embedded [Ordered] provides comparisons
// and the [Column.Asc] and [Column.Desc] methods for sorting. For example,
// Products.InventoryCount.Desc() puts the largest count first.
//
// S and A are the result types of SUM and AVG. They can differ from
// the input type V. In PostgreSQL, SUM(integer) returns bigint.
type Number[T, V, S, A any] struct{ Ordered[T, V] }

func NumericColumn[T, V, S, A any](name string) Number[T, V, S, A] {
	return Number[T, V, S, A]{Ordered[T, V]{Column[T, V](name)}}
}

func (n Number[T, V, S, A]) Add(v V) Expr[T, V] {
	return expression[T, V](ast.BinaryExpression(ast.ColumnNode(string(n.Column)), " + ", ast.Value(v)))
}

func (n Number[T, V, S, A]) Sub(v V) Expr[T, V] {
	return expression[T, V](ast.BinaryExpression(ast.ColumnNode(string(n.Column)), " - ", ast.Value(v)))
}

func (n Number[T, V, S, A]) Mul(v V) Expr[T, V] {
	return expression[T, V](ast.BinaryExpression(ast.ColumnNode(string(n.Column)), " * ", ast.Value(v)))
}

func (n Number[T, V, S, A]) Div(v V) Expr[T, V] {
	return expression[T, V](ast.BinaryExpression(ast.ColumnNode(string(n.Column)), " / ", ast.Value(v)))
}

func (n Number[T, V, S, A]) AddExpr(v Value[T, V]) Expr[T, V] {
	return expression[T, V](ast.BinaryExpression(ast.ColumnNode(string(n.Column)), " + ", operand(v)))
}

func (n Number[T, V, S, A]) SubExpr(v Value[T, V]) Expr[T, V] {
	return expression[T, V](ast.BinaryExpression(ast.ColumnNode(string(n.Column)), " - ", operand(v)))
}

func (n Number[T, V, S, A]) MulExpr(v Value[T, V]) Expr[T, V] {
	return expression[T, V](ast.BinaryExpression(ast.ColumnNode(string(n.Column)), " * ", operand(v)))
}

func (n Number[T, V, S, A]) DivExpr(v Value[T, V]) Expr[T, V] {
	return expression[T, V](ast.BinaryExpression(ast.ColumnNode(string(n.Column)), " / ", operand(v)))
}

func Count[T any]() Expr[T, int64] {
	return expression[T, int64](ast.CountStarNode)
}

func (e Expr[T, V]) Count() Expr[T, int64] {
	return expression[T, int64](ast.AggregateNode("COUNT", ast.Read(e).Write))
}

func (e Expr[T, V]) CountDistinct() Expr[T, int64] {
	return expression[T, int64](ast.AggregateNode("COUNT", ast.DistinctArg(ast.Read(e).Write)))
}

func (e Expr[T, V]) Min() Expr[T, V] {
	return e.inherit(expression[T, V](ast.AggregateNode("MIN", ast.Read(e).Write)))
}

func (e Expr[T, V]) Max() Expr[T, V] {
	return e.inherit(expression[T, V](ast.AggregateNode("MAX", ast.Read(e).Write)))
}

func (col Column[T, V]) Count() Expr[T, int64] {
	return expression[T, int64](ast.AggregateNode("COUNT", ast.ColumnNode(string(col))))
}

func (col Column[T, V]) CountDistinct() Expr[T, int64] {
	return expression[T, int64](ast.AggregateNode("COUNT", ast.DistinctArg(ast.ColumnNode(string(col)))))
}

func (col Ordered[T, V]) Min() Expr[T, V] {
	return expression[T, V](ast.AggregateNode("MIN", ast.ColumnNode(string(col.Column))))
}

func (col Ordered[T, V]) Max() Expr[T, V] {
	return expression[T, V](ast.AggregateNode("MAX", ast.ColumnNode(string(col.Column))))
}

func (n Number[T, V, S, A]) Sum() Expr[T, S] {
	return expression[T, S](ast.AggregateNode("SUM", ast.ColumnNode(string(n.Column))))
}

func (n Number[T, V, S, A]) Avg() Expr[T, A] {
	return expression[T, A](ast.AggregateNode("AVG", ast.ColumnNode(string(n.Column))))
}

func (n Number[T, V, S, A]) SumDistinct() Expr[T, S] {
	return expression[T, S](ast.AggregateNode("SUM", ast.DistinctArg(ast.ColumnNode(string(n.Column)))))
}

func (n Number[T, V, S, A]) AvgDistinct() Expr[T, A] {
	return expression[T, A](ast.AggregateNode("AVG", ast.DistinctArg(ast.ColumnNode(string(n.Column)))))
}

// SetCount leaves assignment conversion and overflow checks to the database.
//
//go:noinline
func (n Number[T, V, S, A]) SetCount(count Expr[T, int64]) Assignment[T] {
	return n.SetExpr(expression[T, V](ast.Read(count).Write))
}
