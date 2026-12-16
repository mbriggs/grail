package arel

import "errors"

func limitedCountCore(q selectCore, maxRows int) projectedQuery {
	sliced, err := q.slice(0, maxRows)
	if err != nil {
		return failedProjected(err)
	}
	return projectedQuery{emptyInput: sliced.emptyPage(), render: func(c *compiler, _ bool) {
		sliced.appendCount(c)
	}}
}

// LimitedCount counts at most maxRows results from the existing page.
// Counting outside the select keeps DISTINCT and grouped results intact.
func LimitedCount[T any](src Source[T], maxRows int) Projection[int64] {
	pq := limitedCountCore(requiredSource(src).core, maxRows)
	return calculation[int64](pq, "0")
}

func countOfCore(q selectCore, write node) projectedQuery {
	if write == nil {
		return projectedQuery{}
	}
	if len(q.having) == 0 && (q.limit != nil || q.offset != nil) {
		if err := calculationError(q); err != nil {
			return failedProjected(err)
		}
		q.projects = []node{aliasNode(write, "value")}
		page := selectCore{alias: "counted", derived: q.appendSQL}
		count := selectColumnFrom(page, aggregateNode("COUNT", columnNode("value")))
		count.emptyInput = q.emptyPage()
		return count
	}
	if q.distinct {
		write = distinctArg(write)
	}
	var zero node
	if len(q.having) > 0 {
		zero = zeroNode
	}
	return calculationCore(q, aggregateNode("COUNT", write), zero)
}

// CountOf counts non-NULL values. A page selects its rows before counting,
// except with HAVING, where the page applies to the single aggregate row.
// With Distinct the page consists of distinct values, including a possible NULL.
func CountOf[T, V any](src Source[T], value Value[T, V]) Projection[int64] {
	pq := countOfCore(requiredSource(src).core, operand(value))
	return calculation[int64](pq, "0")
}

type aggregateColumn[T, V, S, A any] interface {
	Value[T, V]
	Sum() Expr[T, S]
	SumDistinct() Expr[T, S]
	Avg() Expr[T, A]
	AvgDistinct() Expr[T, A]
	sumZero() (node, string)
}

func (n Number[T, V, S, A]) sumZero() (node, string) { return zeroNode, "0" }

// Sum returns zero for empty or all-NULL input. For SQL NULL use n.Sum().
func Sum[T, V, S, A any, N aggregateColumn[T, V, S, A]](src Source[T], n N) Projection[S] {
	q := requiredSource(src).core
	sum := n.Sum
	if q.distinct {
		sum = n.SumDistinct
	}
	zero, literal := n.sumZero()
	return calculation[S](calculationCore(q, sum().write, zero), literal)
}

// Average keeps the database's native average type and returns nil for NULL.
func Average[T, V, S, A any, N aggregateColumn[T, V, S, A]](src Source[T], n N) Projection[*A] {
	q := requiredSource(src).core
	avg := n.Avg
	if q.distinct {
		avg = n.AvgDistinct
	}
	return calculation[*A](calculationCore(q, avg().write, nil), "")
}

// Minimum and Maximum ignore NULLs and return nil if no values remain.
func Minimum[T, V any](src Source[T], v interface{ Min() Expr[T, V] }) Projection[*V] {
	if v == nil {
		return Projection[*V]{}
	}
	return extremum(src, v.Min())
}
func Maximum[T, V any](src Source[T], v interface{ Max() Expr[T, V] }) Projection[*V] {
	if v == nil {
		return Projection[*V]{}
	}
	return extremum(src, v.Max())
}

func extremum[T, V any](src Source[T], e Expr[T, V]) Projection[*V] {
	p := calculation[*V](calculationCore(requiredSource(src).core, e.write, nil), "")
	p.literal = nullableLiteral(e.literal)
	return p
}

// COUNT and SUM yield zero. Nullable extrema and averages yield nil.
// Numeric wrappers such as pgtype.Numeric need a valid SQL zero.
func calculation[V any](query projectedQuery, zero string) Projection[V] {
	p := Projection[V]{projectedQuery: query}
	if query.emptyInput {
		p.constant = func() (V, error) {
			var v V
			if s, ok := any(&v).(interface{ Scan(any) error }); ok {
				err := s.Scan(zero)
				return v, err
			}
			return v, nil
		}
	}
	return p
}

func calculationError(q selectCore) error {
	switch {
	case q.lock != "":
		return errors.New("arel: use Derived to calculate over locked rows")
	case len(q.group) > 0:
		return errors.New("arel: use SelectInto with aggregate expressions for grouped results")
	case len(q.distinctOn) > 0:
		return errors.New("arel: use Derived to calculate over DISTINCT ON rows")
	case !q.validBounds():
		return errors.New("arel: negative calculation bound")
	}
	return nil
}

//go:noinline
func failedProjected(err error) projectedQuery {
	return projectedQuery{render: func(c *compiler, _ bool) {
		if c.err == nil {
			c.err = err
		}
	}}
}

func zeroNode(c *compiler, _ string) { c.WriteByte('0') }

// An ungrouped aggregate produces one row unless pagination or HAVING
// removes it. A scalar subquery converts that missing row to SQL NULL
// before applying the operation's empty-result convention.
func calculationCore(q selectCore, expr, zero node) projectedQuery {
	if expr == nil {
		return projectedQuery{}
	}
	if err := calculationError(q); err != nil {
		return failedProjected(err)
	}
	q.omitOrder = true
	q.distinct = false
	wrap := q.limit != nil || q.offset != nil || len(q.having) > 0
	if wrap {
		expr = scalarNode(selectColumnFrom(q, expr))
	}
	if zero != nil {
		expr = coalesceNode(expr, zero)
	}
	if !wrap {
		return selectColumnFrom(q, expr)
	}
	return projectedQuery{emptyInput: q.emptyPage(), render: func(c *compiler, _ bool) {
		c.WriteString("SELECT ")
		expr(c, "")
	}}
}
