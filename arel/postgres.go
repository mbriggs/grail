package arel

// EqAny compares a scalar column to a single PostgreSQL array parameter.
// Nil and empty slices match no rows. The driver must support the array
// type inferred from the column. The slice is copied, its elements are not.
func EqAny[T, V any](col Field[T, V], values []V) Predicate[T] {
	p := anyPred(field(col), value(append([]V{}, values...)))
	p.local = true
	return Predicate[T]{core: p}
}

// ArrayFrom builds a PostgreSQL array from a one-column query in result
// order. An empty result produces an empty array.
func ArrayFrom[T, V any](p Projection[V]) Expr[T, []V] {
	return Expr[T, []V]{write: func(c *compiler, _ string) {
		c.postgresOnly("ARRAY subquery")
		c.writeString("ARRAY(")
		p.write(c)
		c.writeByte(')')
	}}
}

func (a Array[T, V]) ContainsAll(values []V) Predicate[T] { return a.compare(" @> ", value(values)) }
func (a Array[T, V]) ContainedBy(values []V) Predicate[T] { return a.compare(" <@ ", value(values)) }
func (a Array[T, V]) Overlaps(values []V) Predicate[T]    { return a.compare(" && ", value(values)) }

type JSONB[T, V any] struct{ Column[T, V] }

func (j JSONB[T, V]) Contains(v V) Predicate[T]          { return j.compare(" @> ", value(v)) }
func (j JSONB[T, V]) ContainedBy(v V) Predicate[T]       { return j.compare(" <@ ", value(v)) }
func (j JSONB[T, V]) HasKey(key string) Predicate[T]     { return j.compare(" ? ", value(key)) }
func (j JSONB[T, V]) HasAny(keys ...string) Predicate[T] { return j.compare(" ?| ", value(keys)) }
func (j JSONB[T, V]) HasAll(keys ...string) Predicate[T] { return j.compare(" ?& ", value(keys)) }
func (j JSONB[T, V]) Path(keys ...string) Expr[T, V] {
	return Expr[T, V]{write: binaryExpression(columnNode(string(j.Column)), " #> ", value(keys))}
}
func (j JSONB[T, V]) TextAt(keys ...string) Expr[T, string] {
	return Expr[T, string]{write: binaryExpression(columnNode(string(j.Column)), " #>> ", value(keys))}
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
	return r.compare(" @> ", bindAsNode(schema, r.Subtype, v))
}
func (r Range[T, V, B]) Overlaps(v V) Predicate[T]      { return r.compare(" && ", value(v)) }
func (r Range[T, V, B]) ContainsRange(v V) Predicate[T] { return r.compare(" @> ", value(v)) }
func (r Range[T, V, B]) ContainedBy(v V) Predicate[T]   { return r.compare(" <@ ", value(v)) }
func (r Range[T, V, B]) Adjacent(v V) Predicate[T]      { return r.compare(" -|- ", value(v)) }

// SQLite functions with the same names silently convert text case.
//
//go:noinline
func rangeBoundNode(name, col string) node {
	fn := callNode("", name, []node{columnNode(col)})
	return func(c *compiler, s string) {
		c.postgresOnly("range bounds")
		fn(c, s)
	}
}

func (r Range[T, V, B]) Lower() Expr[T, B] {
	return Expr[T, B]{write: rangeBoundNode("lower", string(r.Column))}
}
func (r Range[T, V, B]) Upper() Expr[T, B] {
	return Expr[T, B]{write: rangeBoundNode("upper", string(r.Column))}
}

//go:noinline
func textSearchPred(col, config, query string) predCore {
	cfg, search := value(config), value(query)
	return predCore{local: true, write: func(c *compiler, s string) {
		c.postgresOnly("text search")
		c.writeString("to_tsvector(")
		cfg(c, "")
		c.writeString("::text::regconfig, ")
		c.qualified(s, col)
		c.writeString(") @@ websearch_to_tsquery(")
		cfg(c, "")
		c.writeString("::text::regconfig, ")
		search(c, "")
		c.writeByte(')')
	}}
}

// Search uses PostgreSQL web search syntax with an explicit text configuration.
func (t Text[T]) Search(config, query string) Predicate[T] {
	return Predicate[T]{core: textSearchPred(string(t.Column), config, query)}
}

type TSVector[T, V any] struct{ Column[T, V] }

func (t TSVector[T, V]) Search(config, query string) Predicate[T] {
	return Predicate[T]{core: tsvectorMatchPred(string(t.Column), "websearch_to_tsquery", config, query)}
}

// PlainSearch treats words like OR and NOT as search terms.
func (t TSVector[T, V]) PlainSearch(config, query string) Predicate[T] {
	return Predicate[T]{core: tsvectorMatchPred(string(t.Column), "plainto_tsquery", config, query)}
}

func tsvectorMatchPred(col, function, config, query string) predCore {
	cfg, search := value(config), value(query)
	return predCore{local: true, write: comparison(columnNode(col), " @@ ", func(c *compiler, _ string) {
		c.writeString(function + "(")
		cfg(c, "")
		c.writeString("::text::regconfig, ")
		search(c, "")
		c.writeByte(')')
	})}
}

func currentTimestampNode(c *compiler, _ string) { c.writeString("CURRENT_TIMESTAMP") }

func CurrentTimestamp[T, V any]() Expr[T, V] { return Expr[T, V]{write: currentTimestampNode} }

// Interval supports PostgreSQL duration aggregates without the
// interval-by-interval multiplication and division implied by Number.
type Interval[T, V any] struct{ Ordered[T, V] }

func intervalZero(c *compiler, _ string)         { c.writeString("INTERVAL '0'") }
func (n Interval[T, V]) sumZero() (node, string) { return intervalZero, "00:00:00" }

//go:noinline
func intervalAggregate(name string, arg node) node {
	agg := aggregateNode(name, arg)
	return func(c *compiler, s string) {
		c.postgresOnly("interval aggregate")
		agg(c, s)
	}
}

func (n Interval[T, V]) Sum() Expr[T, V] {
	return Expr[T, V]{write: intervalAggregate("SUM", columnNode(string(n.Column)))}
}
func (n Interval[T, V]) Avg() Expr[T, V] {
	return Expr[T, V]{write: intervalAggregate("AVG", columnNode(string(n.Column)))}
}
func (n Interval[T, V]) SumDistinct() Expr[T, V] {
	return Expr[T, V]{write: intervalAggregate("SUM", distinctArg(columnNode(string(n.Column))))}
}
func (n Interval[T, V]) AvgDistinct() Expr[T, V] {
	return Expr[T, V]{write: intervalAggregate("AVG", distinctArg(columnNode(string(n.Column))))}
}
