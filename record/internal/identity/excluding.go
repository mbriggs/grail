// Package identity builds predicates for generated model keys.
package identity

import (
	"errors"

	"github.com/mbriggs/grail/arel"
	"github.com/mbriggs/grail/record/internal/batch"
)

func fields[T any](key batch.Key) []arel.Expr[*T, any] {
	cols := make([]arel.Expr[*T, any], len(key.Columns))
	for i := range key.Columns {
		cols[i] = batch.KeyExpr[T](key, i)
	}
	return cols
}

func Rows[T any](schema *batch.Schema[T], rows []T) arel.Predicate[*T] {
	key := schema.Primary()
	if len(key.Columns) == 0 {
		return arel.InvalidPredicate[*T](errors.New("record: exclusion requires a primary key"))
	}
	keys := make([][]any, len(rows))
	for i := range rows {
		tuple, err := schema.Identity(&rows[i])
		if err != nil {
			return arel.InvalidPredicate[*T](err)
		}
		keys[i] = tuple
	}
	return arel.InTuples(fields[T](key), keys).Not()
}

func Query[T any](schema *batch.Schema[T], src arel.Source[*T]) arel.Predicate[*T] {
	key := schema.Primary()
	if len(key.Columns) == 0 {
		return arel.InvalidPredicate[*T](errors.New("record: exclusion requires a primary key"))
	}
	return arel.InKeyQuery(fields[T](key), src).Not()
}
