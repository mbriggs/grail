package arel

import "slices"

type CTE struct {
	name  string
	write func(*compiler)
}

func Named[T any](name string, src Source[T]) CTE { return CTE{name, src.Query().appendSQL} }
func (q Select[T]) With(ctes ...CTE) Select[T] {
	q.ctes = append(slices.Clip(q.ctes), ctes...)
	return q
}
func (q Select[T]) WithRecursive(ctes ...CTE) Select[T] { q.recursive = true; return q.With(ctes...) }
func (c *compiler) with(items []CTE, recursive bool) {
	if len(items) == 0 {
		return
	}
	c.WriteString("WITH ")
	if recursive {
		c.WriteString("RECURSIVE ")
	}
	for i, item := range items {
		if i > 0 {
			c.WriteString(", ")
		}
		c.ident(item.name)
		c.WriteString(" AS (")
		item.write(c)
		c.WriteByte(')')
	}
	c.WriteByte(' ')
}

func Derived[T any](src Source[T], alias string) Select[T] {
	return Select[T]{alias: alias, derived: src.Query().appendSQL}
}

// SQLite compound operands are simple SELECTs. Keep branch-local clauses
// inside a derived table so they cannot paginate the entire compound.
func (q Select[T]) operand(c *compiler) {
	if c.dialect == SQLite {
		if len(q.ctes) == 0 && len(q.order) == 0 && q.limit == nil && q.offset == nil {
			q.appendSQL(c)
			return
		}
		c.WriteString("SELECT * FROM ")
	}
	c.WriteByte('(')
	q.appendSQL(c)
	c.WriteByte(')')
}

// Set operations produce a derived source. Later clauses apply to the whole set.
func (q Select[T]) set(op string, other Source[T]) Select[T] {
	right := other.Query()
	return Select[T]{alias: q.qualifier(), derived: func(c *compiler) {
		if op == "INTERSECT ALL" || op == "EXCEPT ALL" {
			c.postgresOnly(op)
		}
		q.operand(c)
		c.WriteString(" " + op + " ")
		right.operand(c)
	}}
}
func (q Select[T]) Union(other Source[T]) Select[T]        { return q.set("UNION", other) }
func (q Select[T]) UnionAll(other Source[T]) Select[T]     { return q.set("UNION ALL", other) }
func (q Select[T]) Intersect(other Source[T]) Select[T]    { return q.set("INTERSECT", other) }
func (q Select[T]) IntersectAll(other Source[T]) Select[T] { return q.set("INTERSECT ALL", other) }
func (q Select[T]) Except(other Source[T]) Select[T]       { return q.set("EXCEPT", other) }
func (q Select[T]) ExceptAll(other Source[T]) Select[T]    { return q.set("EXCEPT ALL", other) }

func Exists[T, R any](src Source[R]) Predicate[T] {
	q := src.Query()
	return Predicate[T]{write: func(c *compiler, _ string) { c.WriteString("EXISTS ("); q.appendSQL(c); c.WriteByte(')') }}
}
func NotExists[T, R any](src Source[R]) Predicate[T] { return Exists[T](src).Not() }
func Scalar[T, V any](p Projection[V]) Expr[T, V] {
	return Expr[T, V]{write: func(c *compiler, _ string) { c.WriteByte('('); p.write(c); c.WriteByte(')') }}
}
func (col Column[T, V]) NotInQuery(p Projection[V]) Predicate[T] { return col.InQuery(p).Not() }

// Recursive keeps UNION ALL at the root of the CTE as required by PostgreSQL.
func Recursive[T any](name string, seed, step Source[T]) CTE {
	a, b := seed.Query(), step.Query()
	return CTE{name, func(c *compiler) {
		a.operand(c)
		c.WriteString(" UNION ALL ")
		if c.dialect == SQLite {
			// SQLite requires the recursive reference directly in FROM.
			if len(b.ctes) > 0 {
				c.postgresOnly("WITH on a recursive step")
			}
			b.appendSQL(c)
			return
		}
		b.operand(c)
	}}
}
