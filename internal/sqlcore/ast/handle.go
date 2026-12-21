package ast

// Handle lets arel and the record compiler share an opaque value without
// publishing mutable query state. The public types bind the row and result
// types at the API boundary.
type Handle[V any] struct{ value V }

type handle[V any] interface{ ~struct{ value V } }

func Wrap[H handle[V], V any](v V) H { return H{value: v} }
func Read[H handle[V], V any](h H) V { return Handle[V](h).value }

func ReadAll[H handle[V], V any](hs []H) []V {
	out := make([]V, len(hs))
	for i, h := range hs {
		out[i] = Read(h)
	}
	return out
}

func WrapAll[H handle[V], V any](values []V) []H {
	if len(values) == 0 {
		return nil
	}
	out := make([]H, len(values))
	for i, v := range values {
		out[i] = Wrap[H](v)
	}
	return out
}

func (h *Handle[V]) Edit() *V { return &h.value }

type RowProjection[R any] struct {
	Query  ProjectedQuery
	Fields []func(*R) any
}

type Expression[V any] struct {
	Write Node
	// Calendar days and timestamps share a Go type but encode differently.
	Literal func(V) Node
	// Only local expressions can be evaluated again on a grouped write target.
	Local bool
}

type Projection[V any] struct {
	Literal  func(V) Node
	Constant func() (V, error)
	Query    ProjectedQuery
}
