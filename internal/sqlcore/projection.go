package sqlcore

import (
	"github.com/mbriggs/grail/arel"
	"github.com/mbriggs/grail/internal/sqlcore/ast"
)

// KnownRows reports the local result of a selection over None or Limit(0). Call after
// compilation so invalid projections still report their normal build errors.
func KnownRows[R any](selection arel.Selection[R]) ([]R, bool, error) {
	switch p := selection.(type) {
	case *arel.Projection[R]:
		return KnownRows[R](*p)
	case *arel.RowProjection[R]:
		return KnownRows[R](*p)
	case arel.Projection[R]:
		data := ast.Read(p)
		if data.Constant != nil {
			v, err := data.Constant()
			if err != nil {
				return nil, true, err
			}
			return []R{v}, true, nil
		}
		if data.Query.EmptyInput {
			return []R{}, true, nil
		}
	case arel.RowProjection[R]:
		if ast.Read(p).Query.EmptyInput {
			return []R{}, true, nil
		}
	}
	return nil, false, nil
}

// Nullable preserves SQL NULL when scanning a single projected value.
func Nullable[V any](p arel.Projection[V]) arel.Projection[*V] {
	data := ast.Read(p)
	out := ast.Projection[*V]{Query: data.Query, Literal: nullableLiteral(data.Literal)}
	if data.Constant != nil {
		out.Constant = func() (*V, error) { v, err := data.Constant(); return &v, err }
	}
	return ast.Wrap[arel.Projection[*V]](out)
}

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
