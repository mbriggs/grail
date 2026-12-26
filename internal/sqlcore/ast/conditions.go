package ast

import (
	"errors"
	"fmt"
	"slices"
)

// Condition is a yes or no question about one row, with the name its caller gave it.
type Condition struct {
	Name string
	Test PredCore
}

// ConditionCounts counts the rows of q that meet each condition.
func ConditionCounts(q SelectCore, conditions []Condition) (SelectCore, error) {
	if q.Limit != nil || q.Offset != nil {
		return q, errors.New("arel: a limit or offset would apply after counting; count before paging")
	}
	if err := rowShape(q); err != nil {
		return q, err
	}
	q.omitOrder = true
	q.FullRecord = false
	q.Projects = make([]Node, len(conditions))
	for i, condition := range conditions {
		q.Projects[i] = condition.countNode
	}
	return q, nil
}

// ConditionRows reads the key of each row of q with one flag per condition.
//
// A second column says whether the key is NULL, since some Go types scan NULL
// as an ordinary value.
func ConditionRows(q SelectCore, key Node, conditions []Condition) (SelectCore, error) {
	if err := rowShape(q); err != nil {
		return q, err
	}
	q.FullRecord = false
	q.Projects = append(make([]Node, 0, len(conditions)+2), key, Comparison(key, " IS NULL", nil))
	for _, condition := range conditions {
		q.Projects = append(q.Projects, condition.flagNode)
	}
	q.Order = slices.Clone(q.Order)
	for i, order := range q.Order {
		q.Order[i].Write = func(c *Compiler, s string) { c.row(s, order.Write) }
	}
	return q, nil
}

func rowShape(q SelectCore) error {
	switch {
	case q.Lock != "":
		return errors.New("arel: conditions can't be read with a row lock")
	case q.Grouped():
		return errors.New("arel: conditions describe single rows; use SelectInto for grouped results")
	case q.Distinct || len(q.DistinctOn) > 0:
		return errors.New("arel: conditions describe single rows; use Derived for distinct rows")
	}
	return nil
}

func (q Condition) countNode(c *Compiler, s string) {
	c.writeString("COUNT(*) FILTER (WHERE ")
	q.test(c, s)
	c.writeByte(')')
}

// A comparison with NULL is neither true nor false. Both forms read it as no.
func (q Condition) flagNode(c *Compiler, s string) {
	if c.dialect == SQLite {
		// IS TRUE could compare with a column named true.
		c.writeString("CASE WHEN ")
		q.test(c, s)
		c.writeString(" THEN 1 ELSE 0 END")
		return
	}
	c.writeByte('(')
	q.test(c, s)
	c.writeString(") IS TRUE")
}

func (q Condition) test(c *Compiler, s string) {
	if c.err != nil {
		return
	}
	if q.Test.Write == nil {
		c.err = errors.New("arel: missing predicate")
	} else {
		c.row(s, q.Test.Write)
	}
	if c.err != nil {
		c.err = fmt.Errorf("condition %q: %w", q.Name, c.err)
	}
}

// row renders n as a value of one row. An aggregate there would collapse the
// result. SQLite accepts that and answers with one arbitrary row.
func (c *Compiler) row(s string, n Node) {
	outer := c.rowOnly
	c.rowOnly = true
	n.render(c, s)
	c.rowOnly = outer
}

// subquery starts a SELECT and returns a function that ends it. Its aggregates
// are its own, unless they read only the rows of an enclosing query.
//
//go:noinline
func (c *Compiler) subquery(q SelectCore) func() {
	rowOnly := c.rowOnly
	c.rowOnly = false
	c.levels = append(c.levels, func(alias string) bool {
		return c.dialect.sameAlias(alias, q.Qualifier()) || q.joinsAlias(c.dialect, alias)
	})
	return func() {
		c.rowOnly = rowOnly
		c.levels = c.levels[:len(c.levels)-1]
	}
}

// aggregateReads records whose columns the argument of one aggregate reads.
type aggregateReads struct {
	level       int // where the aggregate is written
	here, above bool
}

// reference finds the nearest query that owns alias. A column of a query inside
// the argument doesn't decide whose aggregate it is.
func (c *Compiler) reference(alias string) {
	if len(c.reads) == 0 {
		return
	}
	owner := -1 // the query around the condition
	for i, owns := range slices.Backward(c.levels) {
		if owns(alias) {
			owner = i
			break
		}
	}
	for i := range c.reads {
		read := &c.reads[i]
		read.here = read.here || owner == read.level
		read.above = read.above || owner < read.level
	}
}

// aggregate renders the call, which must describe the rows of its own SELECT.
// SQL gives an aggregate to the query whose columns it reads, so
// MAX(outer.id) in a subquery collapses the outer query.
func (c *Compiler) aggregate(call func()) {
	if c.err != nil {
		return
	}
	if c.rowOnly {
		c.err = errors.New("arel: an aggregate describes many rows; put it in a subquery")
		return
	}
	if len(c.levels) == 0 {
		call()
		return
	}
	n := len(c.reads)
	c.reads = append(c.reads, aggregateReads{level: len(c.levels) - 1})
	call()
	read := c.reads[n]
	c.reads = c.reads[:n]
	if c.err == nil && read.above && !read.here {
		c.err = errors.New("arel: an aggregate in a subquery must read a column of that subquery")
	}
}

func TrueNode(c *Compiler, _ string) { c.truth(true) }
