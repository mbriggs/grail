// Package arel builds typed SQL queries independently of models and drivers.
// The type parameter on Select and Column identifies the row a predicate belongs to.
package arel

import "github.com/mbriggs/grail/internal/sqlcore/ast"

// Dialect controls syntax during traversal, including nested queries.
type Dialect = ast.Dialect

const PostgreSQL = ast.PostgreSQL
const SQLite = ast.SQLite

// Argument is a bound value cast to a schema-qualified PostgreSQL type.
type Argument ast.Handle[ast.Argument]

// Arg snapshots binary keys so reusing a row buffer cannot retarget a scope.
func Arg(schema, name string, value any) Argument {
	return ast.Wrap[Argument](ast.Arg(schema, name, value))
}

// Equal compares the SQL type and value for key deduplication. Floating NaNs
// match, including inside arrays. Database collations do not apply.
func (a Argument) Equal(b Argument) bool { return ast.Read(a).Equal(ast.Read(b)) }
