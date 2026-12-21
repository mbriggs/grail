package sqlcore

import (
	"github.com/mbriggs/grail/arel"
	"github.com/mbriggs/grail/internal/sqlcore/ast"
)

// JoinParent exposes canonical referenced keys for reverse association loads.
func JoinParent[T any](q arel.Select[T], table, source string, keys, foreign []string) (arel.Select[T], string) {
	core, alias := ast.Read(q).JoinParent(table, source, keys, foreign)
	return ast.Wrap[arel.Select[T]](core), alias
}

// References matches the actual referenced row inside the child statement.
// A child column may use a different collation or affinity. Creation inherits
// the supplied key values under the corresponding child column names.
func References[T any](table string, keys, foreign []string, args []arel.Argument) arel.Predicate[T] {
	return ast.Wrap[arel.Predicate[T]](ast.ReferencesPred(table, keys, foreign, ast.ReadAll(args)))
}

// SQLiteCollate applies a named SQLite collation to both ordering and comparison.
func SQLiteCollate[T, V any](expr arel.Expr[T, V], name string) arel.Expr[T, V] {
	return ast.Wrap[arel.Expr[T, V]](ast.Expression[V]{Write: ast.SqliteCollateNode(ast.Read(expr).Write, name)})
}
