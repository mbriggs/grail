package arel

import (
	"errors"
	"fmt"
	"slices"
)

// Source lets query consumers project and join a Select without executing it.
type Source[T any] interface{ Query() Select[T] }

func requiredSource[T any](src Source[T]) Select[T] {
	if src == nil {
		return Select[T]{core: selectCore{derived: missingSource}}
	}
	return src.Query()
}

func missingSource(c *compiler) { missingOperand(c, "") }

type selectCore struct {
	from                 source
	derived              func(*compiler)
	projects, distinctOn []node
	group                []groupTerm
	distinct, fullRecord bool
	having               []predCore
	ctes                 []CTE
	recursive            bool
	lock, wait           string
	lockOf               []string
	alias                string
	joins                []joinCore
	filters              []predCore
	createWith           []assignCore
	incompleteKey        bool
	none, omitOrder      bool
	order                []orderCore
	limit, offset        *int
}

// Select is an immutable SELECT. Branches share only read-only data.
type Select[T any] struct{ core selectCore }

func From[T any](schema, name string) Select[T] {
	return Select[T]{core: selectCore{from: tableSource(schema, name)}}
}

// FromView builds a read-only source. Filtered writes derived from it
// fail even when the database would allow an update through the view.
func FromView[T any](schema, name string) Select[T] {
	q := From[T](schema, name)
	q.core.from.readOnly = true
	return q
}

func Function[T any](schema, name string, args ...Argument) Select[T] {
	return Select[T]{core: selectCore{from: source{schema: schema, name: name, function: true, arguments: slices.Clone(args)}}}
}

func (q Select[T]) Query() Select[T]          { return q }
func (q Select[T]) As(alias string) Select[T] { q.core.alias = alias; return q }

//go:noinline
func (q selectCore) qualifier() string {
	if q.alias != "" {
		return q.alias
	}
	return q.from.name
}

func falseNode(c *compiler, _ string) { c.WriteString("FALSE") }

//go:noinline
func (q selectCore) markNone() selectCore {
	if !q.none {
		q.none = true
		q.filters = append(slices.Clip(q.filters), predCore{write: falseNode})
	}
	return q
}

// None adds a permanent false predicate. The SQL remains correct inside
// joins and subqueries even when the outer query must still execute.
func (q Select[T]) None() Select[T] { q.core = q.core.markNone(); return q }

// IsNone reports an explicit None scope, independently of pagination.
func (q Select[T]) IsNone() bool { return q.core.none }

func (q Select[T]) Where(p ...Predicate[T]) Select[T] {
	q.core.filters = append(slices.Clip(q.core.filters), unwrapPreds(p)...)
	return q
}
func (q Select[T]) Order(o ...Order[T]) Select[T] {
	q.core.order = append(slices.Clip(q.core.order), unwrapOrders(o)...)
	return q
}
func (q Select[T]) Limit(n int) Select[T]  { q.core.limit = &n; return q }
func (q Select[T]) Offset(n int) Select[T] { q.core.offset = &n; return q }

func (q Select[T]) Join(j Join[T]) Select[T] {
	q.core.joins = append(slices.Clip(q.core.joins), j.core)
	return q
}

// BuildCount counts rows after pagination, discarding irrelevant ordering.
func (q Select[T]) BuildCount() (string, []any, error) {
	return q.core.buildCountFor(PostgreSQL)
}

// Even an empty page must reach PostgreSQL when its WITH clause writes.
func (q selectCore) emptyPage() bool {
	if !q.none && (q.limit == nil || *q.limit != 0) {
		return false
	}
	for _, item := range q.ctes {
		if item.mutates {
			return false
		}
	}
	return true
}

// LimitZero reports whether the query explicitly requests no rows.
func (q Select[T]) LimitZero() bool { return q.core.limit != nil && *q.core.limit == 0 }

func (q selectCore) buildCountFor(d Dialect) (string, []any, error) {
	c := compiler{dialect: d}
	q.appendCount(&c)
	return c.result()
}

func (q Select[T]) BuildCountFor(d Dialect) (string, []any, error) {
	return q.core.buildCountFor(d)
}

func (q selectCore) appendCount(c *compiler) {
	c.WriteString("SELECT count(*) FROM (")
	q.appendCardinalityRows(c)
	c.WriteString(") AS counted")
}

func (q selectCore) grouped() bool { return len(q.group) > 0 || len(q.having) > 0 }

// Sorting cannot change the number of rows on a page. Keep it when
// choosing which rows to lock or which DISTINCT ON representative wins.
// CountOf has separate rules because NULLs on the page affect its result.
func (q selectCore) appendCardinalityRows(c *compiler) {
	if q.lock == "" && len(q.distinctOn) == 0 {
		q.omitOrder = true
		if q.grouped() && (q.fullRecord || len(q.projects) == 0) {
			// HAVING alone forms one group, even over zero input rows.
			// Group sizes can repeat, so keep duplicates.
			q.projects = []node{countStarNode}
			q.distinct = false
		}
	}
	q.appendSQL(c)
}

//go:noinline
func (q selectCore) firstQuery() selectCore {
	if q.limit == nil || *q.limit > 1 {
		n := 1
		q.limit = &n
	}
	return q
}

// FirstQuery applies a one-row cap without widening LIMIT 0.
func (q Select[T]) FirstQuery() Select[T] { q.core = q.core.firstQuery(); return q }

func (q Select[T]) appendSQL(c *compiler) { q.core.appendSQL(c) }

func (q selectCore) appendSQL(c *compiler) {
	if (q.limit != nil && *q.limit < 0) || (q.offset != nil && *q.offset < 0) {
		c.err = errors.New("arel: negative limit or offset")
		return
	}
	c.with(q.ctes, q.recursive)
	s := q.qualifier()
	q.appendSource(c, s)
	q.appendConditions(c, s)
	q.appendOrder(c, s)
	if q.none {
		c.WriteString(" LIMIT 0")
	} else if q.limit != nil {
		c.WriteString(" LIMIT ")
		c.bind(*q.limit)
	}
	if q.offset != nil {
		if c.dialect == SQLite && q.limit == nil && !q.none {
			c.WriteString(" LIMIT -1")
		}
		c.WriteString(" OFFSET ")
		c.bind(*q.offset)
	}
	if q.lock != "" {
		c.postgresOnly("row locks")
		c.WriteString(q.lock)
		q.appendLockTargets(c, s)
		c.WriteString(q.wait)
	}
}

func conditions(c *compiler, s, prefix string, parts []predCore) {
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

func (q selectCore) appendOrder(c *compiler, s string) {
	if len(q.order) == 0 || c.err != nil {
		return
	}
	if q.omitOrder {
		// Validate discarded expressions without allocating slots in the statement.
		probe := compiler{dialect: c.dialect}
		orders(&probe, s, q.order)
		c.err = probe.err
		return
	}
	c.WriteString(" ORDER BY ")
	orders(c, s, q.order)
}

func orders(c *compiler, s string, items []orderCore) {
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
func (q Select[T]) Project(items ...Term[T]) Select[T] {
	q.core.projects = nodes(items)
	q.core.fullRecord = false
	return q
}

// ProjectRecord pins the full record columns for generated readers. Group
// counts can omit those columns while preserving explicit Project reports.
func (q Select[T]) ProjectRecord(columns []Term[T]) Select[T] {
	q = q.Project(columns...)
	q.core.fullRecord = !slices.ContainsFunc(q.core.projects, func(n node) bool { return n == nil })
	return q
}

func (q Select[T]) Distinct() Select[T] { q.core.distinct = true; q.core.distinctOn = nil; return q }
func (q Select[T]) DistinctOn(items ...Term[T]) Select[T] {
	q.core.distinct = false
	q.core.distinctOn = nodes(items)
	return q
}

type groupTerm struct {
	column string
	write  node
}

func (q Select[T]) GroupBy(items ...Term[T]) Select[T] {
	q.core.group = slices.Clip(q.core.group)
	for _, item := range items {
		var term groupTerm
		if item != nil {
			term.write = item.term(nil)
		}
		if col, ok := item.(Target[T]); ok {
			term.column = col.target(nil)
		}
		q.core.group = append(q.core.group, term)
	}
	return q
}
func (q Select[T]) Having(p ...Predicate[T]) Select[T] {
	q.core.having = append(slices.Clip(q.core.having), unwrapPreds(p)...)
	return q
}

func (q Select[T]) ForUpdate() Select[T]      { q.core.lock = " FOR UPDATE"; return q }
func (q Select[T]) ForShare() Select[T]       { q.core.lock = " FOR SHARE"; return q }
func (q Select[T]) ForKeyShare() Select[T]    { q.core.lock = " FOR KEY SHARE"; return q }
func (q Select[T]) ForNoKeyUpdate() Select[T] { q.core.lock = " FOR NO KEY UPDATE"; return q }

// LockOf restricts the chosen row lock to named sources in this SELECT.
// Use the alias for an aliased table. A later call replaces the list.
func (q Select[T]) LockOf(name string, more ...string) Select[T] {
	if q.core.lock == "" {
		panic("arel: choose a row lock before LockOf")
	}
	q.core.lockOf = append([]string{name}, more...)
	return q
}

func (q selectCore) appendLockTargets(c *compiler, base string) {
	for i, name := range q.lockOf {
		if c.err != nil {
			return
		}
		if name != base && !q.joinsAlias(c.dialect, name) {
			c.err = fmt.Errorf("arel: unknown row lock target %q", name)
			return
		}
		if i == 0 {
			c.WriteString(" OF ")
		} else {
			c.WriteString(", ")
		}
		c.ident(name)
	}
}

func (q Select[T]) NoWait() Select[T]     { q.core = q.core.waitForLock(" NOWAIT"); return q }
func (q Select[T]) SkipLocked() Select[T] { q.core = q.core.waitForLock(" SKIP LOCKED"); return q }

//go:noinline
func (q selectCore) waitForLock(wait string) selectCore {
	if q.lock == "" {
		panic("arel: choose a row lock before NoWait or SkipLocked")
	}
	q.wait = wait
	return q
}

func (q selectCore) appendSource(c *compiler, s string) {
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
		j.write(c, s)
	}
}
func (q selectCore) appendConditions(c *compiler, s string) {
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
	if q.none && q.grouped() {
		// Ungrouped HAVING and ROLLUP grand totals can produce a group
		// even after WHERE FALSE.
		q.having = append(slices.Clip(q.having), predCore{write: falseNode})
	}
	conditions(c, s, " HAVING ", q.having)
}
