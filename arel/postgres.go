package arel

import "github.com/mbriggs/grail/internal/sqlcore/ast"

// EqAny compares a scalar column to a single PostgreSQL array parameter.
// Nil and empty slices match no rows. The driver must support the array
// type inferred from the column. The slice is copied, its elements are not.
func EqAny[T, V any](col Field[T, V], values []V) Predicate[T] {
	p := ast.AnyPred(field(col), list(values))
	p.Local = true
	return ast.Wrap[Predicate[T]](p)
}

// list copies values. A nil slice would be sent as NULL, which hides every row
// even from a negated predicate, so it becomes an empty one.
func list[V any](values []V) ast.Node { return ast.Value(append([]V{}, values...)) }

// ContainsAll and the other methods that take a list read nil as an empty one.
func (a Array[T, V]) ContainsAll(values []V) Predicate[T] {
	return a.compare(" @> ", list(values))
}

func (a Array[T, V]) ContainedBy(values []V) Predicate[T] {
	return a.compare(" <@ ", list(values))
}

func (a Array[T, V]) Overlaps(values []V) Predicate[T] { return a.compare(" && ", list(values)) }

type JSONB[T, V any] struct{ Column[T, V] }

func (j JSONB[T, V]) Contains(v V) Predicate[T]          { return j.compare(" @> ", ast.Value(v)) }
func (j JSONB[T, V]) ContainedBy(v V) Predicate[T]       { return j.compare(" <@ ", ast.Value(v)) }
func (j JSONB[T, V]) HasKey(key string) Predicate[T]     { return j.compare(" ? ", ast.Value(key)) }
func (j JSONB[T, V]) HasAny(keys ...string) Predicate[T] { return j.compare(" ?| ", list(keys)) }
func (j JSONB[T, V]) HasAll(keys ...string) Predicate[T] { return j.compare(" ?& ", list(keys)) }

func (j JSONB[T, V]) Path(keys ...string) Expr[T, V] {
	return expression[T, V](ast.BinaryExpression(ast.ColumnNode(string(j.Column)), " #> ", list(keys)))
}

func (j JSONB[T, V]) TextAt(keys ...string) Expr[T, string] {
	return expression[T, string](ast.BinaryExpression(ast.ColumnNode(string(j.Column)), " #>> ", list(keys)))
}

// Range keeps the element type separate from the range itself.
type Range[T, V, B any] struct {
	Column[T, V]
	Subtype string
	// SubtypeSchema defaults to pg_catalog for built-in ranges.
	SubtypeSchema string
}

func (r Range[T, V, B]) Contains(v B) Predicate[T] {
	// Disambiguate element containment from range containment.
	schema := r.SubtypeSchema
	if schema == "" {
		schema = "pg_catalog"
	}
	return r.compare(" @> ", ast.BindAsNode(schema, r.Subtype, v))
}

func (r Range[T, V, B]) Overlaps(v V) Predicate[T]      { return r.compare(" && ", ast.Value(v)) }
func (r Range[T, V, B]) ContainsRange(v V) Predicate[T] { return r.compare(" @> ", ast.Value(v)) }
func (r Range[T, V, B]) ContainedBy(v V) Predicate[T]   { return r.compare(" <@ ", ast.Value(v)) }
func (r Range[T, V, B]) Adjacent(v V) Predicate[T]      { return r.compare(" -|- ", ast.Value(v)) }

func (r Range[T, V, B]) Lower() Expr[T, B] {
	return expression[T, B](ast.RangeBoundNode("lower", string(r.Column)))
}

func (r Range[T, V, B]) Upper() Expr[T, B] {
	return expression[T, B](ast.RangeBoundNode("upper", string(r.Column)))
}

// Search uses PostgreSQL web search syntax with an explicit text configuration. An index on
// to_tsvector('english', title) serves it, if config is the same. Config is a lowercase name, such as english or public.recipes.
func (t Text[T]) Search(config, query string) Predicate[T] {
	return ast.Wrap[Predicate[T]](ast.TextSearchPred(string(t.Column), config, query))
}

type TSVector[T, V any] struct{ Column[T, V] }

func (t TSVector[T, V]) Search(config, query string) Predicate[T] {
	return ast.Wrap[Predicate[T]](ast.TsvectorMatchPred(string(t.Column), "websearch_to_tsquery", config, query))
}

// PlainSearch treats words like OR and NOT as search terms.
func (t TSVector[T, V]) PlainSearch(config, query string) Predicate[T] {
	return ast.Wrap[Predicate[T]](ast.TsvectorMatchPred(string(t.Column), "plainto_tsquery", config, query))
}

// Interval supports PostgreSQL duration aggregates without the
// interval-by-interval multiplication and division implied by Number.
type Interval[T, V any] struct{ Ordered[T, V] }

func (n Interval[T, V]) sumZero() (ast.Node, string) { return ast.IntervalZero, "00:00:00" }

func (n Interval[T, V]) Sum() Expr[T, V] {
	return expression[T, V](ast.IntervalAggregate("SUM", ast.ColumnNode(string(n.Column))))
}

func (n Interval[T, V]) Avg() Expr[T, V] {
	return expression[T, V](ast.IntervalAggregate("AVG", ast.ColumnNode(string(n.Column))))
}

func (n Interval[T, V]) SumDistinct() Expr[T, V] {
	return expression[T, V](ast.IntervalAggregate("SUM", ast.DistinctArg(ast.ColumnNode(string(n.Column)))))
}

func (n Interval[T, V]) AvgDistinct() Expr[T, V] {
	return expression[T, V](ast.IntervalAggregate("AVG", ast.DistinctArg(ast.ColumnNode(string(n.Column)))))
}
