package sqlcore

import (
	"github.com/mbriggs/grail/arel"
	"github.com/mbriggs/grail/internal/sqlcore/ast"
)

func CurrentTimestamp[T, V any]() arel.Expr[T, V] {
	return ast.Wrap[arel.Expr[T, V]](ast.Expression[V]{Write: ast.CurrentTimestampNode})
}
