package sqlcore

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
	return Expr[T, V]{write: binaryExpression(columnNode(string(n.Column)), " + ", value(v))}
}
func (n Number[T, V, S, A]) Sub(v V) Expr[T, V] {
	return Expr[T, V]{write: binaryExpression(columnNode(string(n.Column)), " - ", value(v))}
}
func (n Number[T, V, S, A]) Mul(v V) Expr[T, V] {
	return Expr[T, V]{write: binaryExpression(columnNode(string(n.Column)), " * ", value(v))}
}
func (n Number[T, V, S, A]) Div(v V) Expr[T, V] {
	return Expr[T, V]{write: binaryExpression(columnNode(string(n.Column)), " / ", value(v))}
}
func (n Number[T, V, S, A]) AddExpr(v Value[T, V]) Expr[T, V] {
	return Expr[T, V]{write: binaryExpression(columnNode(string(n.Column)), " + ", operand(v))}
}
func (n Number[T, V, S, A]) SubExpr(v Value[T, V]) Expr[T, V] {
	return Expr[T, V]{write: binaryExpression(columnNode(string(n.Column)), " - ", operand(v))}
}
func (n Number[T, V, S, A]) MulExpr(v Value[T, V]) Expr[T, V] {
	return Expr[T, V]{write: binaryExpression(columnNode(string(n.Column)), " * ", operand(v))}
}
func (n Number[T, V, S, A]) DivExpr(v Value[T, V]) Expr[T, V] {
	return Expr[T, V]{write: binaryExpression(columnNode(string(n.Column)), " / ", operand(v))}
}

//go:noinline
func aggregateNode(name string, arg node) node {
	if arg == nil {
		return nil
	}
	return func(c *compiler, s string) {
		c.writeString(name)
		c.writeByte('(')
		arg(c, s)
		c.writeByte(')')
	}
}

func countStarNode(c *compiler, _ string) { c.writeString("COUNT(*)") }

func Count[T any]() Expr[T, int64] { return Expr[T, int64]{write: countStarNode} }
func (e Expr[T, V]) Count() Expr[T, int64] {
	return Expr[T, int64]{write: aggregateNode("COUNT", e.write)}
}

//go:noinline
func distinctArg(n node) node {
	if n == nil {
		return nil
	}
	return func(c *compiler, s string) { c.writeString("DISTINCT "); n(c, s) }
}
func (e Expr[T, V]) CountDistinct() Expr[T, int64] {
	return Expr[T, int64]{write: aggregateNode("COUNT", distinctArg(e.write))}
}
func (e Expr[T, V]) Min() Expr[T, V] {
	return e.inherit(Expr[T, V]{write: aggregateNode("MIN", e.write)})
}
func (e Expr[T, V]) Max() Expr[T, V] {
	return e.inherit(Expr[T, V]{write: aggregateNode("MAX", e.write)})
}
func (col Column[T, V]) Count() Expr[T, int64] {
	return Expr[T, int64]{write: aggregateNode("COUNT", columnNode(string(col)))}
}
func (col Column[T, V]) CountDistinct() Expr[T, int64] {
	return Expr[T, int64]{write: aggregateNode("COUNT", distinctArg(columnNode(string(col))))}
}
func (col Ordered[T, V]) Min() Expr[T, V] {
	return Expr[T, V]{write: aggregateNode("MIN", columnNode(string(col.Column)))}
}
func (col Ordered[T, V]) Max() Expr[T, V] {
	return Expr[T, V]{write: aggregateNode("MAX", columnNode(string(col.Column)))}
}
func (n Number[T, V, S, A]) Sum() Expr[T, S] {
	return Expr[T, S]{write: aggregateNode("SUM", columnNode(string(n.Column)))}
}
func (n Number[T, V, S, A]) Avg() Expr[T, A] {
	return Expr[T, A]{write: aggregateNode("AVG", columnNode(string(n.Column)))}
}
func (n Number[T, V, S, A]) SumDistinct() Expr[T, S] {
	return Expr[T, S]{write: aggregateNode("SUM", distinctArg(columnNode(string(n.Column))))}
}
func (n Number[T, V, S, A]) AvgDistinct() Expr[T, A] {
	return Expr[T, A]{write: aggregateNode("AVG", distinctArg(columnNode(string(n.Column))))}
}

// SetCount leaves assignment conversion and overflow checks to the database.
//
//go:noinline
func (n Number[T, V, S, A]) SetCount(count Expr[T, int64]) Assignment[T] {
	return n.SetExpr(Expr[T, V]{write: count.write})
}
