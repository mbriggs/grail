package arel

import "slices"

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

//go:noinline
func filterNode(expr, pred node) node {
	return func(c *compiler, s string) {
		expr.render(c, s)
		c.writeString(" FILTER (WHERE ")
		pred.render(c, s)
		c.writeByte(')')
	}
}

func (e Expr[T, V]) Filter(p Predicate[T]) Expr[T, V] {
	return Expr[T, V]{literal: e.literal, write: filterNode(e.write, p.core.write)}
}

type windowCore struct {
	partition []node
	order     []orderCore
	frame     windowFrame
}

// Window is a reusable inline OVER specification.
type Window[T any] struct{ core windowCore }

func PartitionBy[T any](terms ...Term[T]) Window[T] {
	return Window[T]{core: windowCore{partition: nodes(terms)}}
}
func (w Window[T]) Order(items ...Order[T]) Window[T] {
	w.core.order = append(slices.Clip(w.core.order), unwrapOrders(items)...)
	return w
}
func (w Window[T]) Running() Window[T] {
	return w.RowsBetween(UnboundedPreceding(), CurrentRow())
}
func (w Window[T]) Entire() Window[T] {
	return w.RowsBetween(UnboundedPreceding(), UnboundedFollowing())
}

//go:noinline
func overNode(expr node, w windowCore) node {
	return func(c *compiler, s string) {
		expr.render(c, s)
		c.writeString(" OVER (")
		sep := ""
		if len(w.partition) > 0 {
			c.writeString("PARTITION BY ")
			c.list(s, w.partition, ", ")
			sep = " "
		}
		if len(w.order) > 0 {
			c.writeString(sep + "ORDER BY ")
			orders(c, s, w.order)
			sep = " "
		}
		if w.frame.unit != "" {
			c.writeString(sep)
			w.frame.appendSQL(c, len(w.order))
		}
		c.writeByte(')')
	}
}

func (e Expr[T, V]) Over(w Window[T]) Expr[T, V] {
	return Expr[T, V]{literal: e.literal, write: overNode(e.write, w.core)}
}
func RowNumber[T any]() Expr[T, int64] { return Expr[T, int64]{write: callNode("", "row_number", nil)} }
func Rank[T any]() Expr[T, int64]      { return Expr[T, int64]{write: callNode("", "rank", nil)} }
func DenseRank[T any]() Expr[T, int64] { return Expr[T, int64]{write: callNode("", "dense_rank", nil)} }
func (col Column[T, V]) Lag() Expr[T, V] {
	return Expr[T, V]{write: callNode("", "lag", []node{columnNode(string(col))})}
}
func (col Column[T, V]) Lead() Expr[T, V] {
	return Expr[T, V]{write: callNode("", "lead", []node{columnNode(string(col))})}
}

//go:noinline
func groupTermsNode(keyword string, items []node) node {
	return func(c *compiler, s string) {
		if keyword == "" {
			c.postgresOnly("grouping dimensions")
		} else {
			c.postgresOnly(keyword)
		}
		c.writeString(keyword)
		c.writeByte('(')
		c.list(s, items, ", ")
		c.writeByte(')')
	}
}

// Dimension groups several columns into one unit. With no columns it denotes
// the grand total in GROUPING SETS.
func Dimension[T any](terms ...Term[T]) Term[T] { return rawTerm[T]{groupTermsNode("", nodes(terms))} }
func Rollup[T any](terms ...Term[T]) Term[T] {
	return rawTerm[T]{groupTermsNode("ROLLUP", nodes(terms))}
}
func Cube[T any](terms ...Term[T]) Term[T] { return rawTerm[T]{groupTermsNode("CUBE", nodes(terms))} }
func GroupingSets[T any](terms ...Term[T]) Term[T] {
	return rawTerm[T]{groupTermsNode("GROUPING SETS", nodes(terms))}
}

// SetCount leaves assignment conversion and overflow checks to the database.
func (n Number[T, V, S, A]) SetCount(count Expr[T, int64]) Assignment[T] {
	return n.SetExpr(Expr[T, V]{write: count.write})
}
