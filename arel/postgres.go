package arel

func (a Array[T, V]) ContainsAll(values []V) Predicate[T] { return a.compare(" @> ", value(values)) }
func (a Array[T, V]) ContainedBy(values []V) Predicate[T] { return a.compare(" <@ ", value(values)) }
func (a Array[T, V]) Overlaps(values []V) Predicate[T]    { return a.compare(" && ", value(values)) }

type JSONB[T, V any] struct{ Column[T, V] }

func (j JSONB[T, V]) Contains(v V) Predicate[T]          { return j.compare(" @> ", value(v)) }
func (j JSONB[T, V]) ContainedBy(v V) Predicate[T]       { return j.compare(" <@ ", value(v)) }
func (j JSONB[T, V]) HasKey(key string) Predicate[T]     { return j.compare(" ? ", value(key)) }
func (j JSONB[T, V]) HasAny(keys ...string) Predicate[T] { return j.compare(" ?| ", value(keys)) }
func (j JSONB[T, V]) HasAll(keys ...string) Predicate[T] { return j.compare(" ?& ", value(keys)) }
func (j JSONB[T, V]) Path(keys ...string) Expr[T, V]     { return j.Expr().binary(" #> ", value(keys)) }
func (j JSONB[T, V]) TextAt(keys ...string) Expr[T, string] {
	return Expr[T, string]{write: j.Expr().binary(" #>> ", value(keys)).write}
}

// Range keeps the element type separate from the range itself.
type Range[T, V, B any] struct {
	Column[T, V]
	Subtype string
}

func (r Range[T, V, B]) Contains(v B) Predicate[T] {
	param := value(v)
	return r.compare(" @> ", func(c *compiler, s string) {
		// Disambiguate element containment from range containment.
		param(c, s)
		c.WriteString("::")
		c.qualified("pg_catalog", r.Subtype)
	})
}
func (r Range[T, V, B]) Overlaps(v V) Predicate[T]      { return r.compare(" && ", value(v)) }
func (r Range[T, V, B]) ContainsRange(v V) Predicate[T] { return r.compare(" @> ", value(v)) }
func (r Range[T, V, B]) ContainedBy(v V) Predicate[T]   { return r.compare(" <@ ", value(v)) }
func (r Range[T, V, B]) Adjacent(v V) Predicate[T]      { return r.compare(" -|- ", value(v)) }
func (r Range[T, V, B]) Lower() Expr[T, B]              { return r.bound("lower") }
func (r Range[T, V, B]) Upper() Expr[T, B]              { return r.bound("upper") }

// SQLite functions with the same names silently convert text case.
func (r Range[T, V, B]) bound(name string) Expr[T, B] {
	fn := Call[T, B](name, r)
	return Expr[T, B]{write: func(c *compiler, s string) {
		c.postgresOnly("range bounds")
		fn.write(c, s)
	}}
}

// Search uses PostgreSQL web search syntax with an explicit text configuration.
func (t Text[T]) Search(config, query string) Predicate[T] {
	cfg, search := value(config), value(query)
	return Predicate[T]{write: func(c *compiler, s string) {
		c.postgresOnly("text search")
		c.WriteString("to_tsvector(")
		cfg(c, "")
		c.WriteString("::text::regconfig, ")
		t.Expr().write(c, s)
		c.WriteString(") @@ websearch_to_tsquery(")
		cfg(c, "")
		c.WriteString("::text::regconfig, ")
		search(c, "")
		c.WriteByte(')')
	}}
}

type TSVector[T, V any] struct{ Column[T, V] }

func (t TSVector[T, V]) Search(config, query string) Predicate[T] {
	return t.match("websearch_to_tsquery", config, query)
}

// PlainSearch treats words like OR and NOT as search terms.
func (t TSVector[T, V]) PlainSearch(config, query string) Predicate[T] {
	return t.match("plainto_tsquery", config, query)
}

func (t TSVector[T, V]) match(function, config, query string) Predicate[T] {
	cfg, search := value(config), value(query)
	return t.compare(" @@ ", func(c *compiler, _ string) {
		c.WriteString(function + "(")
		cfg(c, "")
		c.WriteString("::text::regconfig, ")
		search(c, "")
		c.WriteByte(')')
	})
}

func CurrentTimestamp[T, V any]() Expr[T, V] {
	return Expr[T, V]{write: func(c *compiler, _ string) { c.WriteString("CURRENT_TIMESTAMP") }}
}
