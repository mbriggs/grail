package arel

import "github.com/mbriggs/grail/internal/sqlcore"

func Derived[T any](src Scope[T], alias string) Select[T] { return sqlcore.Derived[T](src, alias) }

func Exists[T, R any](src Scope[R]) Predicate[T] { return sqlcore.Exists[T, R](src) }

func Scalar[T, V any](p Projection[V]) Expr[T, V] { return sqlcore.Scalar[T, V](p) }
