package arel

import "slices"

// Number keeps the PostgreSQL result types for SUM and AVG separate from
// the input type. For example SUM(integer) returns bigint.
type Number[T, V, S, A any] struct{ Ordered[T, V] }

func NumericColumn[T, V, S, A any](name string) Number[T, V, S, A] {
	return Number[T, V, S, A]{Ordered[T, V]{Column[T, V](name)}}
}
func (n Number[T, V, S, A]) Add(v V) Expr[T, V]               { return n.Expr().Add(v) }
func (n Number[T, V, S, A]) Sub(v V) Expr[T, V]               { return n.Expr().Sub(v) }
func (n Number[T, V, S, A]) Mul(v V) Expr[T, V]               { return n.Expr().Mul(v) }
func (n Number[T, V, S, A]) Div(v V) Expr[T, V]               { return n.Expr().Div(v) }
func (n Number[T, V, S, A]) AddExpr(v Value[T, V]) Expr[T, V] { return n.Expr().AddExpr(v) }
func (n Number[T, V, S, A]) SubExpr(v Value[T, V]) Expr[T, V] { return n.Expr().SubExpr(v) }
func (n Number[T, V, S, A]) MulExpr(v Value[T, V]) Expr[T, V] { return n.Expr().MulExpr(v) }
func (n Number[T, V, S, A]) DivExpr(v Value[T, V]) Expr[T, V] { return n.Expr().DivExpr(v) }

//go:noinline
func aggregate[T, V any](name string, arg node) Expr[T, V] {
	if arg == nil {
		return Expr[T, V]{}
	}
	return Expr[T, V]{write: func(c *compiler, s string) {
		c.WriteString(name)
		c.WriteByte('(')
		arg(c, s)
		c.WriteByte(')')
	}}
}
func Count[T any]() Expr[T, int64] {
	return Expr[T, int64]{write: func(c *compiler, _ string) { c.WriteString("COUNT(*)") }}
}
func (e Expr[T, V]) Count() Expr[T, int64] { return aggregate[T, int64]("COUNT", e.write) }

//go:noinline
func distinctArg(n node) node {
	if n == nil {
		return nil
	}
	return func(c *compiler, s string) { c.WriteString("DISTINCT "); n(c, s) }
}
func (e Expr[T, V]) CountDistinct() Expr[T, int64] {
	return aggregate[T, int64]("COUNT", distinctArg(e.write))
}
func (e Expr[T, V]) Min() Expr[T, V]                   { return e.inherit(aggregate[T, V]("MIN", e.write)) }
func (e Expr[T, V]) Max() Expr[T, V]                   { return e.inherit(aggregate[T, V]("MAX", e.write)) }
func (col Column[T, V]) Count() Expr[T, int64]         { return col.Expr().Count() }
func (col Column[T, V]) CountDistinct() Expr[T, int64] { return col.Expr().CountDistinct() }
func (col Ordered[T, V]) Min() Expr[T, V]              { return col.Expr().Min() }
func (col Ordered[T, V]) Max() Expr[T, V]              { return col.Expr().Max() }
func (n Number[T, V, S, A]) Sum() Expr[T, S]           { return aggregate[T, S]("SUM", n.Expr().write) }
func (n Number[T, V, S, A]) Avg() Expr[T, A]           { return aggregate[T, A]("AVG", n.Expr().write) }
func (n Number[T, V, S, A]) SumDistinct() Expr[T, S] {
	return aggregate[T, S]("SUM", distinctArg(n.Expr().write))
}
func (n Number[T, V, S, A]) AvgDistinct() Expr[T, A] {
	return aggregate[T, A]("AVG", distinctArg(n.Expr().write))
}
func (e Expr[T, V]) Filter(p Predicate[T]) Expr[T, V] {
	return Expr[T, V]{literal: e.literal, write: func(c *compiler, s string) {
		e.write.render(c, s)
		c.WriteString(" FILTER (WHERE ")
		p.write.render(c, s)
		c.WriteByte(')')
	}}
}

// Window is a reusable inline OVER specification.
type Window[T any] struct {
	partition []node
	order     []Order[T]
	frame     string
}

func PartitionBy[T any](terms ...Term[T]) Window[T] { return Window[T]{partition: nodes(terms)} }
func (w Window[T]) Order(items ...Order[T]) Window[T] {
	w.order = append(slices.Clip(w.order), items...)
	return w
}
func (w Window[T]) Running() Window[T] {
	w.frame = "ROWS BETWEEN UNBOUNDED PRECEDING AND CURRENT ROW"
	return w
}
func (w Window[T]) Entire() Window[T] {
	w.frame = "ROWS BETWEEN UNBOUNDED PRECEDING AND UNBOUNDED FOLLOWING"
	return w
}
func (e Expr[T, V]) Over(w Window[T]) Expr[T, V] {
	return Expr[T, V]{literal: e.literal, write: func(c *compiler, s string) {
		e.write.render(c, s)
		c.WriteString(" OVER (")
		sep := ""
		if len(w.partition) > 0 {
			c.WriteString("PARTITION BY ")
			c.list(s, w.partition, ", ")
			sep = " "
		}
		if len(w.order) > 0 {
			c.WriteString(sep + "ORDER BY ")
			orders(c, s, w.order)
			sep = " "
		}
		if w.frame != "" {
			c.WriteString(sep + w.frame)
		}
		c.WriteByte(')')
	}}
}
func RowNumber[T any]() Expr[T, int64]    { return Call[T, int64]("row_number") }
func Rank[T any]() Expr[T, int64]         { return Call[T, int64]("rank") }
func DenseRank[T any]() Expr[T, int64]    { return Call[T, int64]("dense_rank") }
func (col Column[T, V]) Lag() Expr[T, V]  { return Call[T, V]("lag", col) }
func (col Column[T, V]) Lead() Expr[T, V] { return Call[T, V]("lead", col) }

type grouping[T any] struct{ write node }

func (g grouping[T]) term(*T) node { return g.write }

func groupTerms[T any](keyword string, terms []Term[T]) Term[T] {
	items := nodes(terms)
	return grouping[T]{func(c *compiler, s string) {
		if keyword == "" {
			c.postgresOnly("grouping dimensions")
		} else {
			c.postgresOnly(keyword)
		}
		c.WriteString(keyword)
		c.WriteByte('(')
		c.list(s, items, ", ")
		c.WriteByte(')')
	}}
}

// Dimension groups several columns into one unit. With no columns it denotes
// the grand total in GROUPING SETS.
func Dimension[T any](terms ...Term[T]) Term[T]    { return groupTerms("", terms) }
func Rollup[T any](terms ...Term[T]) Term[T]       { return groupTerms("ROLLUP", terms) }
func Cube[T any](terms ...Term[T]) Term[T]         { return groupTerms("CUBE", terms) }
func GroupingSets[T any](terms ...Term[T]) Term[T] { return groupTerms("GROUPING SETS", terms) }

// SetCount leaves assignment conversion and overflow checks to the database.
func (n Number[T, V, S, A]) SetCount(count Expr[T, int64]) Assignment[T] {
	return n.SetExpr(Expr[T, V]{write: count.write})
}
