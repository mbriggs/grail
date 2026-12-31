package arel

import "github.com/mbriggs/grail/internal/sqlcore/ast"

// CountOf counts non-NULL values. A page selects its rows before counting,
// except with HAVING, where the page applies to the single aggregate row.
// With Distinct the page consists of distinct values, including a possible NULL.
func CountOf[T, V any](src Scope[T], value Value[T, V]) Projection[int64] {
	pq := ast.CountOfCore(scopeCore(src), operand(value))
	return calculation[int64](pq, "0")
}

type aggregateColumn[T, V, S, A any] interface {
	Value[T, V]
	Sum() Expr[T, S]
	SumDistinct() Expr[T, S]
	Avg() Expr[T, A]
	AvgDistinct() Expr[T, A]
	sumZero() (ast.Node, string)
}

func (n Number[T, V, S, A]) sumZero() (ast.Node, string) { return ast.ZeroNode, "0" }

// Sum returns zero for empty or all-NULL input. For SQL NULL use n.Sum().
//
// Sum, Average, Minimum and Maximum read every row that the scope matches, so they refuse
// one with a limit or offset, unless the limit is zero. To calculate over a page, wrap it: Sum(Derived(page, "page"), n).
func Sum[T, V, S, A any, N aggregateColumn[T, V, S, A]](src Scope[T], n N) Projection[S] {
	q := scopeCore(src)
	sum := n.Sum
	if q.Distinct {
		sum = n.SumDistinct
	}
	zero, literal := n.sumZero()
	return calculation[S](ast.WholeCalculationCore(q, ast.Read(sum()).Write, zero), literal)
}

// Average keeps the database's native average type and returns nil for NULL.
func Average[T, V, S, A any, N aggregateColumn[T, V, S, A]](src Scope[T], n N) Projection[*A] {
	q := scopeCore(src)
	avg := n.Avg
	if q.Distinct {
		avg = n.AvgDistinct
	}
	return calculation[*A](ast.WholeCalculationCore(q, ast.Read(avg()).Write, nil), "")
}

// Minimum and Maximum ignore NULLs and return nil if no values remain.
func Minimum[T, V any](src Scope[T], v interface{ Min() Expr[T, V] }) Projection[*V] {
	if v == nil {
		return Projection[*V]{}
	}
	return extremum(src, v.Min())
}

func Maximum[T, V any](src Scope[T], v interface{ Max() Expr[T, V] }) Projection[*V] {
	if v == nil {
		return Projection[*V]{}
	}
	return extremum(src, v.Max())
}

func extremum[T, V any](src Scope[T], e Expr[T, V]) Projection[*V] {
	p := calculation[*V](ast.WholeCalculationCore(scopeCore(src), ast.Read(e).Write, nil), "")
	p.edit().Literal = nullableLiteral(ast.Read(e).Literal)
	return p
}

// COUNT and SUM yield zero. Nullable extrema and averages yield nil.
// Numeric wrappers such as pgtype.Numeric need a valid SQL zero.
func calculation[V any](query ast.ProjectedQuery, zero string) Projection[V] {
	p := ast.Wrap[Projection[V]](ast.Projection[V]{Query: query})
	if query.EmptyInput {
		p.edit().Constant = func() (V, error) {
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

func (x *Projection[V]) edit() *ast.Projection[V] { return (*ast.Handle[ast.Projection[V]])(x).Edit() }
