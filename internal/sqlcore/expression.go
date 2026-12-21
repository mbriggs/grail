package sqlcore

import (
	"github.com/mbriggs/grail/arel"
	"github.com/mbriggs/grail/internal/sqlcore/ast"
)

func CallIn[T, V any](schema, name string, args ...arel.Term[T]) arel.Expr[T, V] {
	return ast.Wrap[arel.Expr[T, V]](ast.Expression[V]{Write: ast.CallNode(schema, name, nodes(args))})
}

func nodes[T any](terms []arel.Term[T]) []ast.Node {
	return ast.Read(arel.Select[T]{}.Project(terms...)).Projects
}
