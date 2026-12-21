package sqlcore

import (
	"github.com/mbriggs/grail/arel"
	"github.com/mbriggs/grail/internal/catalogsql"
	"github.com/mbriggs/grail/internal/sqlcore/ast"
)

// OnConflictSQL uses the native inference clause of a trusted catalog index,
// including the key list in parentheses and any WHERE predicate. Never pass
// application input or a bare index name here.
func OnConflictSQL[T any](m arel.Mutation[T], dialect arel.Dialect, target catalogsql.Target) arel.Mutation[T] {
	data := ast.Read(m).OnConflict(nil)
	sql := target.SQL()
	data.IndexSQL = &sql
	data.IndexDialect = dialect
	return ast.Wrap[arel.Mutation[T]](data)
}
