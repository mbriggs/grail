package arel

import "github.com/mbriggs/grail/internal/sqlcore/ast"

// Selection describes the projected SQL and the corresponding scan targets.
// Only a single-column Projection can also be used in Scalar and InQuery.
type Selection[R any] interface {
	BuildFor(Dialect) (string, []any, error)
	BuildFirstFor(Dialect) (string, []any, error)
	Destinations(*R) []any
}

// Projection selects one column or expression, preserving its result type.
type Projection[V any] ast.Handle[ast.Projection[V]]

func (col Column[T, V]) SelectFrom(src Scope[T]) Projection[V] {
	return ast.Wrap[Projection[V]](ast.Projection[V]{Query: ast.SelectColumnFrom(scopeCore(src), ast.ColumnNode(string(col)))})
}

func (e Expr[T, V]) SelectFrom(src Scope[T]) Projection[V] {
	return ast.Wrap[Projection[V]](ast.Projection[V]{Query: ast.SelectColumnFrom(scopeCore(src), ast.Read(e).Write), Literal: ast.Read(e).Literal})
}

func (p Projection[V]) Destinations(v *V) []any { return []any{v} }

func nullableLiteral[V any](encode func(V) ast.Node) func(*V) ast.Node {
	if encode == nil {
		return nil
	}
	return func(v *V) ast.Node {
		if v == nil {
			return ast.Value(nil)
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
type RowProjection[R any] ast.Handle[ast.RowProjection[R]]

func (p RowProjection[R]) Destinations(row *R) []any {
	dest := make([]any, len(ast.Read(p).Fields))
	for i, f := range ast.Read(p).Fields {
		dest[i] = f(row)
	}
	return dest
}

// SelectInto replaces the source's select list. Field accessors should return
// pointers into the supplied row and may be called concurrently.
func SelectInto[T, R any](src Scope[T], first Output[T, R], rest ...Output[T, R]) RowProjection[R] {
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
	q := scopeCore(src)
	q.Projects = nodes(terms)
	return ast.Wrap[RowProjection[R]](ast.RowProjection[R]{Query: ast.ProjectedCore(q), Fields: fields})
}

func (p Projection[V]) Build() (string, []any, error) { return ast.Read(p).Query.Build() }

func (p Projection[V]) BuildFor(d Dialect) (string, []any, error) {
	return ast.Read(p).Query.BuildFor(d)
}

func (p Projection[V]) BuildFirstFor(d Dialect) (string, []any, error) {
	return ast.Read(p).Query.BuildFirstFor(d)
}

func (p RowProjection[R]) Build() (string, []any, error) { return ast.Read(p).Query.Build() }

func (p RowProjection[R]) BuildFor(d Dialect) (string, []any, error) {
	return ast.Read(p).Query.BuildFor(d)
}

func (p RowProjection[R]) BuildFirstFor(d Dialect) (string, []any, error) {
	return ast.Read(p).Query.BuildFirstFor(d)
}
