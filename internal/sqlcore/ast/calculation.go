package ast

import "errors"

func LimitedCountCore(q SelectCore, maxRows int) ProjectedQuery {
	sliced, err := q.Slice(0, maxRows)
	if err != nil {
		return failedProjected(err)
	}
	return ProjectedQuery{EmptyInput: sliced.EmptyPage(), render: func(c *Compiler, _ bool) {
		sliced.appendCount(c)
	}}
}

func CountOfCore(q SelectCore, write Node) ProjectedQuery {
	if write == nil {
		return ProjectedQuery{}
	}
	if len(q.Having) == 0 && (q.None || q.Limit != nil || q.Offset != nil) {
		if err := calculationError(q); err != nil {
			return failedProjected(err)
		}
		q.Projects = []Node{AliasNode(write, "value")}
		page := SelectCore{Alias: "counted", Derived: q.AppendSQL}
		count := SelectColumnFrom(page, AggregateNode("COUNT", ColumnNode("value")))
		count.EmptyInput = q.EmptyPage()
		return count
	}
	if q.Distinct {
		write = DistinctArg(write)
	}
	var zero Node
	if len(q.Having) > 0 {
		zero = ZeroNode
	}
	return CalculationCore(q, AggregateNode("COUNT", write), zero)
}

func calculationError(q SelectCore) error {
	switch {
	case q.Lock != "":
		return errors.New("arel: use Derived to calculate over locked rows")
	case len(q.Group) > 0:
		return errors.New("arel: use SelectInto with aggregate expressions for grouped results")
	case len(q.DistinctOn) > 0:
		return errors.New("arel: use Derived to calculate over DISTINCT ON rows")
	case !q.ValidBounds():
		return errors.New("arel: negative calculation bound")
	}
	return nil
}

//go:noinline
func failedProjected(err error) ProjectedQuery {
	return ProjectedQuery{render: func(c *Compiler, _ bool) {
		if c.err == nil {
			c.err = err
		}
	}}
}

func ZeroNode(c *Compiler, _ string) { c.writeByte('0') }

// WholeCalculationCore refuses a page. SQL would apply the page to the single result, which
// gives the total of every row without a word. An empty page has the same total either way.
func WholeCalculationCore(q SelectCore, expr, zero Node) ProjectedQuery {
	if (q.Limit != nil || q.Offset != nil) && !q.EmptyPage() {
		return failedProjected(errors.New("arel: a limit or offset would apply after calculating; use Derived to calculate over a page"))
	}
	return CalculationCore(q, expr, zero)
}

// CalculationCore builds a scalar aggregate. When pagination or HAVING
// removes the result, a scalar subquery converts the missing row to SQL NULL
// before applying the operation's empty-result convention.
func CalculationCore(q SelectCore, expr, zero Node) ProjectedQuery {
	if expr == nil {
		return ProjectedQuery{}
	}
	if err := calculationError(q); err != nil {
		return failedProjected(err)
	}
	q.omitOrder = true
	q.Distinct = false
	wrap := q.None || q.Limit != nil || q.Offset != nil || len(q.Having) > 0
	if wrap {
		expr = ScalarNode(SelectColumnFrom(q, expr))
	}
	if zero != nil {
		expr = CoalesceNode(expr, zero)
	}
	if !wrap {
		return SelectColumnFrom(q, expr)
	}
	return ProjectedQuery{EmptyInput: q.EmptyPage(), render: func(c *Compiler, _ bool) {
		c.writeString("SELECT ")
		expr(c, "")
	}}
}
