package record

import (
	"context"

	"github.com/mbriggs/grail/arel"
	"github.com/mbriggs/grail/record/internal/assoc"
)

type Through[T, M, R any] = assoc.Through[T, M, R, DB, Relation[R]]
type Links[T, M, R any] = assoc.Links[T, M, R, DB, Relation[R], Execer]

func NewThrough[T, M, R any](base Association[T, R], middle Relation[M], alias string, owner, local, remote []string) Through[T, M, R] {
	return assoc.NewThrough(base, middle.Query(), alias, owner, local, remote)
}

func NewLinks[T, M, R any](path Through[T, M, R], store Store[M], targetKey func(*R) []arel.Argument) Links[T, M, R] {
	return assoc.NewLinks(path, targetKey, store.Create, func(ctx context.Context, db Execer, filters []arel.Predicate[*M]) (int64, error) {
		// PostgreSQL raises a cardinality violation for a duplicate endpoint pair.
		matches := arel.From[*M](store.schema, store.table).Where(filters...)
		single := arel.Scalar[*M](arel.Bind[*M](int32(1)).SelectFrom(matches))
		stmt := arel.Delete[*M](store.schema, store.table).Where(filters...).Where(single.IsNotNull())
		tag, err := Exec(ctx, db, stmt)
		return tag.RowsAffected(), err
	})
}
