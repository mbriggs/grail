package arel

import (
	"errors"
	"slices"
)

// Source lets query consumers project and join a Select without executing it.
type Source[T any] interface{ Query() Select[T] }

// Select is an immutable SELECT. Branches share only read-only data.
type Select[T any] struct {
	from                 source
	derived              func(*compiler)
	projects, distinctOn []node
	group                []groupTerm
	distinct             bool
	having               []Predicate[T]
	ctes                 []CTE
	recursive            bool
	lock, wait           string
	alias                string
	joins                []Join[T]
	filters              []Predicate[T]
	createWith           []Assignment[T]
	incompleteKey        bool
	none                 bool
	order                []Order[T]
	limit, offset        *int
}

func From[T any](schema, name string) Select[T] {
	return Select[T]{from: source{schema: schema, name: name}}
}

func Function[T any](schema, name string, args ...Argument) Select[T] {
	return Select[T]{from: source{schema: schema, name: name, function: true, arguments: slices.Clone(args)}}
}

func (q Select[T]) Query() Select[T]          { return q }
func (q Select[T]) As(alias string) Select[T] { q.alias = alias; return q }
func (q Select[T]) qualifier() string {
	if q.alias != "" {
		return q.alias
	}
	return q.from.name
}

// None adds a permanent false predicate. The SQL remains correct inside
// joins and subqueries even when the outer query must still execute.
func (q Select[T]) None() Select[T] {
	if !q.none {
		q.none = true
		q = q.Where(Predicate[T]{write: func(c *compiler, _ string) { c.WriteString("FALSE") }})
	}
	return q
}

// IsNone reports an explicit None scope, independently of pagination.
func (q Select[T]) IsNone() bool { return q.none }

func (q Select[T]) Where(p ...Predicate[T]) Select[T] {
	q.filters = append(slices.Clip(q.filters), p...)
	return q
}
func (q Select[T]) Order(o ...Order[T]) Select[T] {
	q.order = append(slices.Clip(q.order), o...)
	return q
}
func (q Select[T]) Limit(n int) Select[T]  { q.limit = &n; return q }
func (q Select[T]) Offset(n int) Select[T] { q.offset = &n; return q }

func (q Select[T]) Join(j Join[T]) Select[T] {
	q.joins = append(slices.Clip(q.joins), j)
	return q
}

func (q Select[T]) SQL() (string, []any) {
	var c compiler
	q.appendSQL(&c)
	return c.String(), c.args
}

// CountSQL counts rows after pagination, discarding irrelevant ordering.
func (q Select[T]) CountSQL() (string, []any) {
	text, args, _ := q.BuildCount()
	return text, args
}

func (q Select[T]) BuildCount() (string, []any, error) {
	return q.BuildCountFor(PostgreSQL)
}

// LimitZero reports whether the query explicitly requests no rows.
func (q Select[T]) LimitZero() bool { return q.limit != nil && *q.limit == 0 }

func (q Select[T]) BuildCountFor(d Dialect) (string, []any, error) {
	c := compiler{dialect: d}
	q.appendCount(&c)
	return c.result()
}

func (q Select[T]) appendCount(c *compiler) {
	if q.limit == nil && q.offset == nil {
		q.order = nil
	}
	c.WriteString("SELECT count(*) FROM (")
	q.appendSQL(c)
	c.WriteString(") AS counted")
}

// FirstSQL applies a one-row cap without widening LIMIT 0.
func (q Select[T]) FirstSQL() (string, []any) { return q.FirstQuery().SQL() }

func (q Select[T]) FirstQuery() Select[T] {
	if q.limit == nil || *q.limit > 1 {
		q = q.Limit(1)
	}
	return q
}

func (q Select[T]) appendSQL(c *compiler) {
	if (q.limit != nil && *q.limit < 0) || (q.offset != nil && *q.offset < 0) {
		c.err = errors.New("arel: negative limit or offset")
		return
	}
	c.with(q.ctes, q.recursive)
	s := q.qualifier()
	c.WriteString("SELECT ")
	if q.distinct {
		c.WriteString("DISTINCT ")
	}
	if len(q.distinctOn) > 0 {
		c.postgresOnly("DISTINCT ON")
		c.WriteString("DISTINCT ON (")
		c.list(s, q.distinctOn, ", ")
		c.WriteString(") ")
	}
	if len(q.projects) > 0 {
		c.list(s, q.projects, ", ")
	} else {
		if len(q.joins) > 0 {
			c.ident(s)
			c.WriteByte('.')
		}
		c.WriteByte('*')
	}
	c.WriteString(" FROM ")
	if q.derived != nil {
		c.WriteByte('(')
		q.derived(c)
		c.WriteString(") AS ")
		c.ident(s)
	} else {
		q.from.appendSQL(c)
	}
	if q.alias != "" && q.derived == nil {
		c.WriteString(" AS ")
		c.ident(q.alias)
	}
	for _, j := range q.joins {
		c.WriteString(j.kind)
		j.write(c, s)
	}
	conditions(c, s, " WHERE ", q.filters)
	if len(q.group) > 0 {
		c.WriteString(" GROUP BY ")
		for i, term := range q.group {
			if i > 0 {
				c.WriteString(", ")
			}
			term.write.render(c, s)
		}
	}
	conditions(c, s, " HAVING ", q.having)
	if len(q.order) > 0 {
		c.WriteString(" ORDER BY ")
		orders(c, s, q.order)
	}
	if q.limit != nil {
		c.WriteString(" LIMIT ")
		c.bind(*q.limit)
	}
	if q.offset != nil {
		if c.dialect == SQLite && q.limit == nil {
			c.WriteString(" LIMIT -1")
		}
		c.WriteString(" OFFSET ")
		c.bind(*q.offset)
	}
	if q.lock != "" {
		c.postgresOnly("row locks")
		c.WriteString(q.lock)
		c.WriteString(q.wait)
	}
}

func conditions[T any](c *compiler, s, prefix string, parts []Predicate[T]) {
	for i, p := range parts {
		if p.write == nil {
			c.err = errors.New("arel: missing predicate")
			return
		}
		if i == 0 {
			c.WriteString(prefix)
		} else {
			c.WriteString(" AND ")
		}
		p.write(c, s)
	}
}

func orders[T any](c *compiler, s string, items []Order[T]) {
	for i, o := range items {
		if i > 0 {
			c.WriteString(", ")
		}
		o.write.render(c, s)
		c.WriteString(o.dir)
		c.WriteString(o.nulls)
	}
}

// Project replaces the select list. With no arguments it restores the default.
func (q Select[T]) Project(items ...Term[T]) Select[T] { q.projects = nodes(items); return q }
func (q Select[T]) Distinct() Select[T]                { q.distinct = true; q.distinctOn = nil; return q }
func (q Select[T]) DistinctOn(items ...Term[T]) Select[T] {
	q.distinct = false
	q.distinctOn = nodes(items)
	return q
}

type groupTerm struct {
	column string
	write  node
}

func (q Select[T]) GroupBy(items ...Term[T]) Select[T] {
	q.group = slices.Clip(q.group)
	for _, item := range items {
		var term groupTerm
		if item != nil {
			term.write = item.term(nil)
		}
		if col, ok := item.(Target[T]); ok {
			term.column = col.target(nil)
		}
		q.group = append(q.group, term)
	}
	return q
}
func (q Select[T]) Having(p ...Predicate[T]) Select[T] {
	q.having = append(slices.Clip(q.having), p...)
	return q
}

func (q Select[T]) ForUpdate() Select[T]      { q.lock = " FOR UPDATE"; return q }
func (q Select[T]) ForShare() Select[T]       { q.lock = " FOR SHARE"; return q }
func (q Select[T]) ForKeyShare() Select[T]    { q.lock = " FOR KEY SHARE"; return q }
func (q Select[T]) ForNoKeyUpdate() Select[T] { q.lock = " FOR NO KEY UPDATE"; return q }
func (q Select[T]) NoWait() Select[T]         { return q.waitForLock(" NOWAIT") }
func (q Select[T]) SkipLocked() Select[T]     { return q.waitForLock(" SKIP LOCKED") }

func (q Select[T]) waitForLock(wait string) Select[T] {
	if q.lock == "" {
		panic("arel: choose a row lock before NoWait or SkipLocked")
	}
	q.wait = wait
	return q
}
