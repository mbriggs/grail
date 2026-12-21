package arel

func SQLiteDateColumn[T any](name string) sqliteDate[T] { return sqliteDateColumn[T](name) }
