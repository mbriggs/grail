package arel

import "errors"

// LimitedCount counts at most maxRows results from the existing page.
// Counting outside the select keeps DISTINCT and grouped results intact.
func LimitedCount[T any](src Source[T], maxRows int) Projection[int64] {
	q, err := src.Query().Slice(0, maxRows)
	if err != nil {
		return failedCalculation[int64](err)
	}
	p := Projection[int64]{projectedQuery: projectedQuery{render: func(c *compiler, _ bool) {
		q.appendCount(c)
	}}}
	return onNone(q, p)
}

// CountOf counts non-NULL values. A page selects its rows before counting.
// With Distinct the page consists of distinct values, including a possible NULL.
func CountOf[T, V any](src Source[T], value Value[T, V]) Projection[int64] {
	q := src.Query()
	v := value.Expr()
	if v.write == nil {
		return Projection[int64]{}
	}
	if q.limit != nil || q.offset != nil {
		if err := calculationError(q); err != nil {
			return failedCalculation[int64](err)
		}
		page := Derived(q.Project(v.As("value")), "counted")
		return onNone(q, Column[T, V]("value").Count().SelectFrom(page))
	}
	if q.distinct {
		return onNone(q, calculation(q, v.CountDistinct(), len(q.having) > 0))
	}
	return onNone(q, calculation(q, v.Count(), len(q.having) > 0))
}

// Sum returns zero for empty or all-NULL input. For SQL NULL use n.Sum().
func Sum[T, V, S, A any](src Source[T], n Number[T, V, S, A]) Projection[S] {
	q := src.Query()
	if q.distinct {
		return onNone(q, calculation(q, n.SumDistinct(), true))
	}
	return onNone(q, calculation(q, n.Sum(), true))
}

// Average keeps the database's native average type and returns nil for NULL.
func Average[T, V, S, A any](src Source[T], n Number[T, V, S, A]) Projection[*A] {
	q := src.Query()
	if q.distinct {
		return onNone(q, Nullable(calculation(q, n.AvgDistinct(), false)))
	}
	return onNone(q, Nullable(calculation(q, n.Avg(), false)))
}

// Minimum and Maximum ignore NULLs and return nil if no values remain.
func Minimum[T, V any](src Source[T], v interface{ Min() Expr[T, V] }) Projection[*V] {
	q := src.Query()
	return onNone(q, Nullable(calculation(q, v.Min(), false)))
}
func Maximum[T, V any](src Source[T], v interface{ Max() Expr[T, V] }) Projection[*V] {
	q := src.Query()
	return onNone(q, Nullable(calculation(q, v.Max(), false)))
}

// COUNT and SUM yield zero. Nullable extrema and averages yield nil.
// Numeric wrappers such as pgtype.Numeric need a valid SQL zero.
func onNone[T, V any](q Select[T], p Projection[V]) Projection[V] {
	if q.none {
		p.constant = func() (V, error) {
			var v V
			if s, ok := any(&v).(interface{ Scan(any) error }); ok {
				err := s.Scan("0")
				return v, err
			}
			return v, nil
		}
	}
	return p
}

func calculationError[T any](q Select[T]) error {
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

func failedCalculation[V any](err error) Projection[V] {
	return Projection[V]{projectedQuery: projectedQuery{render: func(c *compiler, _ bool) {
		if c.err == nil {
			c.err = err
		}
	}}}
}

// An ungrouped aggregate produces one row unless pagination or HAVING
// removes it. A scalar subquery converts that missing row to SQL NULL
// before applying the operation's empty-result convention.
func calculation[T, V any](q Select[T], expr Expr[T, V], zero bool) Projection[V] {
	if expr.write == nil {
		return Projection[V]{}
	}
	if err := calculationError(q); err != nil {
		return failedCalculation[V](err)
	}
	q.order = nil
	q.distinct = false
	wrap := q.limit != nil || q.offset != nil || len(q.having) > 0
	if wrap {
		expr = Scalar[T](expr.SelectFrom(q))
	}
	if zero {
		expr = expr.Coalesce(Expr[T, V]{write: func(c *compiler, _ string) { c.WriteByte('0') }})
	}
	if !wrap {
		return expr.SelectFrom(q)
	}
	return Projection[V]{projectedQuery: projectedQuery{render: func(c *compiler, _ bool) {
		c.WriteString("SELECT ")
		expr.write(c, "")
	}}}
}
