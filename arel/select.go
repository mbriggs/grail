package arel

import "github.com/mbriggs/grail/internal/sqlcore"

// Select is an immutable SELECT. Branches share only read-only data.
type Select[T any] = sqlcore.Select[T]

func From[T any](schema, name string) Select[T] { return sqlcore.From[T](schema, name) }

// FromView builds a read-only source. Filtered writes derived from it
// fail even when the database would allow an update through the view.
func FromView[T any](schema, name string) Select[T] { return sqlcore.FromView[T](schema, name) }

func Function[T any](schema, name string, args ...Argument) Select[T] {
	return sqlcore.Function[T](schema, name, args...)
}
