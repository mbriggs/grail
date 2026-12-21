package record

import (
	"errors"

	"github.com/mbriggs/grail/arel"
	"github.com/mbriggs/grail/internal/sqlcore"
)

func fields[T any](key BatchKey) []arel.Expr[*T, any] {
	cols := make([]arel.Expr[*T, any], len(key.Columns))
	for i := range key.Columns {
		cols[i] = keyExpr[T](key, i)
	}
	return cols
}

func excludeRecords[T any](schema *BatchSchema[T], rows []T) arel.Predicate[*T] {
	key := schema.Primary()
	if len(key.Columns) == 0 {
		return sqlcore.InvalidPredicate[*T](errors.New("record: exclusion requires a primary key"))
	}
	keys := make([][]any, len(rows))
	for i := range rows {
		tuple, err := schema.Identity(&rows[i])
		if err != nil {
			return sqlcore.InvalidPredicate[*T](err)
		}
		keys[i] = tuple
	}
	return sqlcore.InTuples(fields[T](key), keys).Not()
}

func excludeScope[T any](schema *BatchSchema[T], src arel.Scope[*T]) arel.Predicate[*T] {
	key := schema.Primary()
	if len(key.Columns) == 0 {
		return sqlcore.InvalidPredicate[*T](errors.New("record: exclusion requires a primary key"))
	}
	return sqlcore.InKeyQuery(fields[T](key), src).Not()
}
