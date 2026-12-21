package arel

import (
	"time"

	"github.com/mbriggs/grail/internal/sqlcore"
)

// Plan carries an immutable select without pulling the entire expression
// and mutation API into every package that imports a generated record.
type Plan[T any] = sqlcore.Plan[T]

// Scope is a select or a typed record collection.
type Scope[T any] = sqlcore.Scope[T]

// Query exposes the full select builder when a scope needs more than
// collection operations. The result preserves the scope's row type.
func Query[T any](src Scope[T]) Select[T] { return sqlcore.Query[T](src) }

// ColumnOf exposes a bare column for joins and expressions. Keep the field
// for comparisons and writes that encode SQLite dates as calendar days.
func ColumnOf[T, V any](field ScalarField[T, V]) Column[T, V] { return sqlcore.ColumnOf[T, V](field) }

// ScalarField is the part of a column needed for record operations.
type ScalarField[T, V any] = sqlcore.ScalarField[T, V]

// OrderedField supports ordering comparisons and inclusive ranges.
type OrderedField[T, V any] = sqlcore.OrderedField[T, V]

// Numeric identifies a numeric column and the database's SUM and AVG types.
type Numeric[T, V, S, A any] = sqlcore.Numeric[T, V, S, A]

// NumberField lets generated records update counters without exposing the
// entire expression builder on every numeric column.
type NumberField[T, V, S, A any] = sqlcore.NumberField[T, V, S, A]

// BindNumber binds the input and aggregate types supplied by recordgen.
func BindNumber[T, V, S, A any](name string) NumberField[T, V, S, A] {
	return sqlcore.BindNumber[T, V, S, A](name)
}

// NumberOf exposes arithmetic and aggregates on a numeric column.
func NumberOf[T, V, S, A any](n Numeric[T, V, S, A]) Number[T, V, S, A] {
	return sqlcore.NumberOf[T, V, S, A](n)
}

// StringField supports PostgreSQL text patterns.
type StringField[T any] = sqlcore.StringField[T]

// SQLiteStringField supports SQLite text patterns.
type SQLiteStringField[T any] = sqlcore.SQLiteStringField[T]

// BindField binds a scalar column to a generated row and value type.
func BindField[T, V any](name string) ScalarField[T, V] { return sqlcore.BindField[T, V](name) }

// BindOrdered binds a scalar with ordered comparisons.
func BindOrdered[T, V any](name string) OrderedField[T, V] { return sqlcore.BindOrdered[T, V](name) }

// BindText binds a PostgreSQL text column.
func BindText[T any](name string) StringField[T] { return sqlcore.BindText[T](name) }

// BindSQLiteDate binds a calendar day with SQLite literal encoding.
func BindSQLiteDate[T any](name string) OrderedField[T, time.Time] {
	return sqlcore.BindSQLiteDate[T](name)
}

// BindSQLiteText binds a SQLite text column.
func BindSQLiteText[T any](name string) SQLiteStringField[T] { return sqlcore.BindSQLiteText[T](name) }
