// Package arel builds typed SQL queries independently of models and drivers.
// The type parameter on Select and Column identifies the row a predicate belongs to.
package arel

import "github.com/mbriggs/grail/internal/sqlcore"

// Dialect controls syntax during traversal, including nested queries.
type Dialect = sqlcore.Dialect

const PostgreSQL = sqlcore.PostgreSQL
const SQLite = sqlcore.SQLite

// Argument is a bound value cast to a schema-qualified PostgreSQL type.
type Argument = sqlcore.Argument

// Arg snapshots binary keys so reusing a row buffer cannot retarget a scope.
func Arg(schema, name string, value any) Argument { return sqlcore.Arg(schema, name, value) }
