package ast

import (
	"errors"
	"fmt"
	"slices"
)

func MissingSource(c *Compiler) { MissingOperand(c, "") }

type SelectCore struct {
	Derived              func(*Compiler)
	Limit, Offset        *int
	Lock, wait           string
	Alias                string
	Filters              []PredCore
	Order                []OrderCore
	Projects, DistinctOn []Node
	Having               []PredCore
	LockOf               []string
	Group                []GroupTerm
	Joins                []JoinCore
	CreateWith           []AssignCore
	From                 Source
	Distinct, FullRecord bool
	None, omitOrder      bool
	incompleteKey        bool
}

//go:noinline
func (q SelectCore) Qualifier() string {
	if q.Alias != "" {
		return q.Alias
	}
	return q.From.Name
}

func falseNode(c *Compiler, _ string) { c.truth(false) }

//go:noinline
func (q SelectCore) MarkNone() SelectCore {
	if !q.None {
		q.None = true
		q.Filters = append(slices.Clip(q.Filters), PredCore{Write: falseNode})
	}
	return q
}

func (q SelectCore) EmptyPage() bool {
	return q.None || q.Limit != nil && *q.Limit == 0
}

func (q SelectCore) BuildCountFor(d Dialect) (string, []any, error) {
	c := Compiler{dialect: d}
	q.appendCount(&c)
	return c.result()
}

func (q SelectCore) appendCount(c *Compiler) {
	c.writeString("SELECT count(*) FROM (")
	q.appendCardinalityRows(c)
	c.writeString(") AS counted")
}

func (q SelectCore) Grouped() bool { return len(q.Group) > 0 || len(q.Having) > 0 }

// Sorting cannot change the number of rows on a page. Keep it when
// choosing which rows to lock or which DISTINCT ON representative wins.
// CountOf has separate rules because NULLs on the page affect its result.
func (q SelectCore) appendCardinalityRows(c *Compiler) {
	if q.Lock == "" && len(q.DistinctOn) == 0 {
		q.omitOrder = true
		if q.Grouped() && (q.FullRecord || len(q.Projects) == 0) {
			// HAVING alone forms one group, even over zero input rows.
			// Group sizes can repeat, so keep duplicates.
			q.Projects = []Node{CountStarNode}
			q.Distinct = false
		}
	}
	q.AppendSQL(c)
}

//go:noinline
func (q SelectCore) FirstQuery() SelectCore {
	if q.Limit == nil || *q.Limit > 1 {
		n := 1
		q.Limit = &n
	}
	return q
}

func (q SelectCore) AppendSQL(c *Compiler) {
	if (q.Limit != nil && *q.Limit < 0) || (q.Offset != nil && *q.Offset < 0) {
		c.err = errors.New("arel: negative limit or offset")
		return
	}
	if c.rowOnly || len(c.levels) > 0 {
		defer c.subquery(q)()
	}
	s := q.Qualifier()
	q.appendSource(c, s)
	q.appendConditions(c, s)
	q.appendOrder(c, s)
	if q.None {
		c.writeString(" LIMIT 0")
	} else if q.Limit != nil {
		c.writeString(" LIMIT ")
		c.bind(*q.Limit)
	}
	if q.Offset != nil {
		if c.dialect == SQLite && q.Limit == nil && !q.None {
			c.writeString(" LIMIT -1")
		}
		c.writeString(" OFFSET ")
		c.bind(*q.Offset)
	}
	if q.Lock != "" {
		c.postgresOnly("row locks")
		c.writeString(q.Lock)
		q.appendLockTargets(c, s)
		c.writeString(q.wait)
	}
}

func conditions(c *Compiler, s, prefix string, parts []PredCore) {
	for i, p := range parts {
		if p.Write == nil {
			c.err = errors.New("arel: missing predicate")
			return
		}
		if i == 0 {
			c.writeString(prefix)
		} else {
			c.writeString(" AND ")
		}
		p.Write(c, s)
	}
}

func (q SelectCore) appendOrder(c *Compiler, s string) {
	if len(q.Order) == 0 || c.err != nil {
		return
	}
	if q.omitOrder {
		// Validate discarded expressions without allocating slots in the statement.
		probe := Compiler{dialect: c.dialect}
		orders(&probe, s, q.Order)
		c.err = probe.err
		return
	}
	c.writeString(" ORDER BY ")
	orders(c, s, q.Order)
}

func orders(c *Compiler, s string, items []OrderCore) {
	for i, o := range items {
		if i > 0 {
			c.writeString(", ")
		}
		o.Write.render(c, s)
		c.writeString(o.Dir)
		c.writeString(o.Nulls)
	}
}

type GroupTerm struct {
	Write  Node
	Column string
}

func (q SelectCore) appendLockTargets(c *Compiler, base string) {
	for i, name := range q.LockOf {
		if c.err != nil {
			return
		}
		if name != base && !q.joinsAlias(c.dialect, name) {
			c.err = fmt.Errorf("arel: unknown row lock target %q", name)
			return
		}
		if i == 0 {
			c.writeString(" OF ")
		} else {
			c.writeString(", ")
		}
		c.ident(name)
	}
}

//go:noinline
func (q SelectCore) WaitForLock(wait string) SelectCore {
	if q.Lock == "" {
		//grail:panic preserve the constructor contract for invalid API usage
		panic("arel: choose a row lock before NoWait or SkipLocked")
	}
	q.wait = wait
	return q
}

func (q SelectCore) appendSource(c *Compiler, s string) {
	c.writeString("SELECT ")
	if q.Distinct {
		c.writeString("DISTINCT ")
	}
	if len(q.DistinctOn) > 0 {
		c.postgresOnly("DISTINCT ON")
		c.writeString("DISTINCT ON (")
		c.list(s, q.DistinctOn, ", ")
		c.writeString(") ")
	}
	if len(q.Projects) > 0 {
		c.list(s, q.Projects, ", ")
	} else {
		if len(q.Joins) > 0 {
			c.ident(s)
			c.writeByte('.')
		}
		c.writeByte('*')
	}
	c.writeString(" FROM ")
	if q.Derived != nil {
		c.writeByte('(')
		q.Derived(c)
		c.writeString(") AS ")
		c.ident(s)
	} else {
		q.From.appendSQL(c)
	}
	if q.Alias != "" && q.Derived == nil {
		c.writeString(" AS ")
		c.ident(q.Alias)
	}
	for _, j := range q.Joins {
		j.write(c, s)
	}
}

func (q SelectCore) appendConditions(c *Compiler, s string) {
	conditions(c, s, " WHERE ", q.Filters)
	if len(q.Group) > 0 {
		c.writeString(" GROUP BY ")
		for i, term := range q.Group {
			if i > 0 {
				c.writeString(", ")
			}
			term.Write.render(c, s)
		}
	}
	if q.None && q.Grouped() {
		// An ungrouped HAVING can produce a row even after WHERE FALSE.
		q.Having = append(slices.Clip(q.Having), PredCore{Write: falseNode})
	}
	conditions(c, s, " HAVING ", q.Having)
}
