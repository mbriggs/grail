package arel

import "github.com/mbriggs/grail/internal/sqlcore"

// Column is relative to the current source. Its qualifier is resolved when
// compiling, so a table, alias and function can share the same column set.
type Column[T, V any] = sqlcore.Column[T, V]

// Field accepts columns and specialized columns with the same row and value types.
type Field[T, V any] = sqlcore.Field[T, V]

// Predicate is a typed boolean expression for a single source.
type Predicate[T any] = sqlcore.Predicate[T]

// Ordered adds inequalities and inclusive ranges to [Column].
// Use [Column.Asc] or [Column.Desc] to order the results.
type Ordered[T, V any] = sqlcore.Ordered[T, V]

type Text[T any] = sqlcore.Text[T]

func TextColumn[T any](name string) Text[T] { return sqlcore.TextColumn[T](name) }

type Array[T, V any] = sqlcore.Array[T, V]

type Order[T any] = sqlcore.Order[T]

// Assignment distinguishes omission from an explicit value or SQL NULL.
type Assignment[T any] = sqlcore.Assignment[T]
