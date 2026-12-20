package arel

import (
	"errors"
	"slices"
)

// CTE defines a named query for With or WithRecursive.
type CTE struct {
	write   func(*compiler)
	hint    string
	name    string
	mutates bool
}

func Named[T any](name string, src Scope[T]) CTE {
	return CTE{name: name, write: scopeCore(src).appendSQL}
}

// Write names an INSERT, UPDATE or DELETE in a top-level PostgreSQL WITH.
// It runs even when the outer query returns no rows. Use Returning on
// the mutation to read its output from another part of the statement.
func Write[T any](name string, m Mutation[T]) CTE {
	return CTE{name: name, mutates: true, write: m.core.appendMutation}
}

// Materialized asks the planner to evaluate the CTE separately.
func (cte CTE) Materialized() CTE {
	cte.hint = "MATERIALIZED "
	return cte
}

// NotMaterialized allows the planner to fold the CTE into its callers.
// The database can still choose to materialize it.
func (cte CTE) NotMaterialized() CTE {
	cte.hint = "NOT MATERIALIZED "
	return cte
}

func (q Select[T]) With(ctes ...CTE) Select[T] {
	q.core.ctes = append(slices.Clip(q.core.ctes), ctes...)
	return q
}
func (q Select[T]) WithRecursive(ctes ...CTE) Select[T] {
	q.core.recursive = true
	return q.With(ctes...)
}
func (c *compiler) with(items []CTE, recursive bool) {
	if len(items) == 0 {
		return
	}
	top := c.sql.Len() == 0
	c.writeString("WITH ")
	if recursive {
		c.writeString("RECURSIVE ")
	}
	for i, item := range items {
		if i > 0 {
			c.writeString(", ")
		}
		if item.write == nil {
			missingSource(c)
			return
		}
		if item.mutates {
			c.postgresOnly("data-changing CTEs")
			if !top || item.hint != "" {
				c.err = errors.New("arel: data-changing CTE requires a top-level WITH without a materialization hint")
				return
			}
		}
		c.ident(item.name)
		c.writeString(" AS ")
		c.writeString(item.hint)
		c.writeByte('(')
		item.write(c)
		c.writeByte(')')
	}
	c.writeByte(' ')
}

func Derived[T any](src Scope[T], alias string) Select[T] {
	return Select[T]{core: selectCore{alias: alias, derived: scopeCore(src).appendSQL}}
}

// SQLite compound operands are simple SELECTs. Keep branch-local clauses
// inside a derived table so they cannot paginate the entire compound.
func (q selectCore) operand(c *compiler) {
	if c.dialect == SQLite {
		if len(q.ctes) == 0 && len(q.order) == 0 && !q.none && q.limit == nil && q.offset == nil {
			q.appendSQL(c)
			return
		}
		c.writeString("SELECT * FROM ")
	}
	c.writeByte('(')
	q.appendSQL(c)
	c.writeByte(')')
}

//go:noinline
func setSelectCore(left selectCore, op string, right selectCore) selectCore {
	return selectCore{alias: left.qualifier(), derived: func(c *compiler) {
		if op == "INTERSECT ALL" || op == "EXCEPT ALL" {
			c.postgresOnly(op)
		}
		left.operand(c)
		c.writeString(" " + op + " ")
		right.operand(c)
	}}
}

// Set operations produce a derived source. Later clauses apply to the whole set.
func (q Select[T]) set(op string, other Scope[T]) Select[T] {
	return Select[T]{core: setSelectCore(q.core, op, scopeCore(other))}
}
func (q Select[T]) Union(other Scope[T]) Select[T]        { return q.set("UNION", other) }
func (q Select[T]) UnionAll(other Scope[T]) Select[T]     { return q.set("UNION ALL", other) }
func (q Select[T]) Intersect(other Scope[T]) Select[T]    { return q.set("INTERSECT", other) }
func (q Select[T]) IntersectAll(other Scope[T]) Select[T] { return q.set("INTERSECT ALL", other) }
func (q Select[T]) Except(other Scope[T]) Select[T]       { return q.set("EXCEPT", other) }
func (q Select[T]) ExceptAll(other Scope[T]) Select[T]    { return q.set("EXCEPT ALL", other) }

//go:noinline
func existsPred(q selectCore) predCore {
	return predCore{write: func(c *compiler, _ string) { q.appendExists(c) }}
}

func (q selectCore) appendExists(c *compiler) {
	c.writeString("EXISTS (")
	q.appendCardinalityRows(c)
	c.writeByte(')')
}

func Exists[T, R any](src Scope[R]) Predicate[T] {
	return Predicate[T]{core: existsPred(scopeCore(src))}
}
func NotExists[T, R any](src Scope[R]) Predicate[T] { return Exists[T](src).Not() }

//go:noinline
func scalarNode(p projectedQuery) node {
	return func(c *compiler, _ string) { c.writeByte('('); p.write(c); c.writeByte(')') }
}

func Scalar[T, V any](p Projection[V]) Expr[T, V] {
	return Expr[T, V]{write: scalarNode(p.projectedQuery), literal: p.literal}
}
func (col Column[T, V]) NotInQuery(p Projection[V]) Predicate[T] { return col.InQuery(p).Not() }

//go:noinline
func recursiveCTE(name string, a, step selectCore) CTE {
	return CTE{name: name, write: func(c *compiler) {
		a.operand(c)
		// A recursive step must reference the CTE directly. The false
		// predicate already eliminates all input without a branch LIMIT.
		b := step
		b.none = false
		c.writeString(" UNION ALL ")
		if c.dialect == SQLite {
			// SQLite requires the recursive reference directly in FROM.
			if len(b.ctes) > 0 || len(b.order) > 0 || b.limit != nil || b.offset != nil {
				c.postgresOnly("branch-local WITH, ORDER BY, LIMIT or OFFSET on a recursive step")
			}
			b.appendSQL(c)
			return
		}
		b.operand(c)
	}}
}

// Recursive keeps UNION ALL at the root of the CTE as required by PostgreSQL.
func Recursive[T any](name string, seed, step Scope[T]) CTE {
	return recursiveCTE(name, scopeCore(seed), scopeCore(step))
}
