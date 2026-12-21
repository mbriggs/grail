package arel

import "github.com/mbriggs/grail/internal/sqlcore"

// Target identifies a column in an INSERT list or conflict target.
type Target[T any] = sqlcore.Target[T]

// Mutation compiles INSERT, UPDATE and DELETE. Build validates the shape before
// returning SQL. UPDATE and DELETE require Where or an explicit AllRows.
type Mutation[T any] = sqlcore.Mutation[T]

func Insert[T any](schema, table string) Mutation[T] { return sqlcore.Insert[T](schema, table) }

func Update[T any](schema, table string) Mutation[T] { return sqlcore.Update[T](schema, table) }

func Delete[T any](schema, table string) Mutation[T] { return sqlcore.Delete[T](schema, table) }

// Statement is the common execution boundary for reads and writes.
type Statement = sqlcore.Statement
