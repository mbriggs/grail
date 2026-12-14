package arel

import "errors"

// Selection describes the projected SQL and the corresponding scan targets.
// Only a single-column Projection can also be used in Scalar and InQuery.
type Selection[R any] interface {
	BuildFor(Dialect) (string, []any, error)
	BuildFirstFor(Dialect) (string, []any, error)
	Destinations(*R) []any
}

type projectedQuery struct {
	render     func(*compiler, bool)
	emptyInput bool
}

//go:noinline
func projectedCore(q selectCore) projectedQuery {
	return projectedQuery{emptyInput: q.emptyPage(), render: func(c *compiler, first bool) {
		if first {
			q.firstQuery().appendSQL(c)
		} else {
			q.appendSQL(c)
		}
	}}
}

func (p projectedQuery) appendTo(c *compiler, first bool) {
	if p.render == nil {
		if c.err == nil {
			c.err = errors.New("arel: invalid projection")
		}
		return
	}
	p.render(c, first)
}

func (p projectedQuery) write(c *compiler) { p.appendTo(c, false) }
func (p projectedQuery) SQL() (string, []any) {
	text, args, _ := p.Build()
	return text, args
}
func (p projectedQuery) Build() (string, []any, error) { return p.BuildFor(PostgreSQL) }
func (p projectedQuery) BuildFor(d Dialect) (string, []any, error) {
	c := compiler{dialect: d}
	p.write(&c)
	return c.result()
}

// BuildFirstFor caps the query at one row, preserving LIMIT 0 and the existing order.
func (p projectedQuery) BuildFirstFor(d Dialect) (string, []any, error) {
	c := compiler{dialect: d}
	p.appendTo(&c, true)
	return c.result()
}

// Projection selects one column or expression, preserving its result type.
type Projection[V any] struct {
	projectedQuery
	literal func(V) node // retained for comparisons on Scalar
	// A scalar calculation over an empty page still returns a single row.
	constant func() (V, error)
}

// KnownRows reports the local result of a selection over None or Limit(0). Call after
// compilation so invalid projections still report their normal build errors.
func KnownRows[R any](selection Selection[R]) ([]R, bool, error) {
	known, ok := selection.(interface{ knownRows() ([]R, bool, error) })
	if !ok {
		return nil, false, nil
	}
	return known.knownRows()
}

func (p Projection[V]) knownRows() ([]V, bool, error) {
	if p.constant != nil {
		v, err := p.constant()
		if err != nil {
			return nil, true, err
		}
		return []V{v}, true, nil
	}
	if p.emptyInput {
		return []V{}, true, nil
	}
	return nil, false, nil
}

//go:noinline
func selectColumnFrom(q selectCore, write node) projectedQuery {
	if write == nil {
		return projectedQuery{}
	}
	q.projects = []node{write}
	return projectedCore(q)
}

func (col Column[T, V]) SelectFrom(src Source[T]) Projection[V] {
	return Projection[V]{projectedQuery: selectColumnFrom(src.Query().core, columnNode(string(col)))}
}
func (e Expr[T, V]) SelectFrom(src Source[T]) Projection[V] {
	return Projection[V]{projectedQuery: selectColumnFrom(src.Query().core, e.write), literal: e.literal}
}
func (p Projection[V]) Destinations(v *V) []any { return []any{v} }

// Nullable preserves SQL NULL when scanning a single projected value.
func Nullable[V any](p Projection[V]) Projection[*V] {
	out := Projection[*V]{projectedQuery: p.projectedQuery, literal: nullableLiteral(p.literal)}
	if p.constant != nil {
		out.constant = func() (*V, error) { v, err := p.constant(); return &v, err }
	}
	return out
}

func nullableLiteral[V any](encode func(V) node) func(*V) node {
	if encode == nil {
		return nil
	}
	return func(v *V) node {
		if v == nil {
			return value(nil)
		}
		return encode(*v)
	}
}

// Output pairs a source expression with a field of the destination row.
type Output[T, R any] struct {
	term Term[T]
	dest func(*R) any
}

// Into binds an expression to a field of the same Go type.
func Into[T, R, V any](v Value[T, V], field func(*R) *V) Output[T, R] {
	if field == nil {
		return Output[T, R]{}
	}
	return Output[T, R]{v, func(r *R) any { return field(r) }}
}

// IntoNull preserves a nullable result in a pointer field.
func IntoNull[T, R, V any](v Value[T, V], field func(*R) **V) Output[T, R] {
	if field == nil {
		return Output[T, R]{}
	}
	return Output[T, R]{v, func(r *R) any { return field(r) }}
}

// RowProjection scans a list of expressions in declaration order.
type RowProjection[R any] struct {
	projectedQuery
	fields []func(*R) any
}

func (p RowProjection[R]) knownRows() ([]R, bool, error) {
	if p.emptyInput {
		return []R{}, true, nil
	}
	return nil, false, nil
}

func (p RowProjection[R]) Destinations(row *R) []any {
	dest := make([]any, len(p.fields))
	for i, f := range p.fields {
		dest[i] = f(row)
	}
	return dest
}

// SelectInto replaces the source's select list. Field accessors should return
// pointers into the supplied row and may be called concurrently.
func SelectInto[T, R any](src Source[T], first Output[T, R], rest ...Output[T, R]) RowProjection[R] {
	terms := make([]Term[T], 1, 1+len(rest))
	fields := make([]func(*R) any, 1, 1+len(rest))
	terms[0], fields[0] = first.term, first.dest
	for _, o := range rest {
		terms = append(terms, o.term)
		fields = append(fields, o.dest)
	}
	for _, term := range terms {
		if term == nil || term.term(nil) == nil {
			return RowProjection[R]{}
		}
	}
	q := src.Query().core
	q.projects = nodes(terms)
	return RowProjection[R]{projectedCore(q), fields}
}
