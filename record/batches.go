package record

import (
	"context"
	"errors"

	"github.com/jackc/pgx/v5"

	"github.com/mbriggs/grail/arel"
	"github.com/mbriggs/grail/record/internal/batch"
)

// BatchOptions defaults to 1000 rows ordered by ascending primary key.
// Start and Finish include both endpoints and read only the ordered fields.
type BatchOptions[T any] = batch.Options[T]
type BatchSchema[T any] = batch.Schema[T]
type BatchKey = batch.Key

// WithBatchSchema attaches immutable cursor metadata supplied by recordgen.
func (q Relation[T]) WithBatchSchema(s *BatchSchema[T]) Relation[T] { q.batches = s; return q }

// FindInBatches reads one page at a time and stops on the first error.
func (q Relation[T]) FindInBatches(ctx context.Context, db DB, opts BatchOptions[T], visit func([]T) error) error {
	return batch.Run(ctx, q.query, arel.PostgreSQL, q.batches, opts, func(page arel.Select[*T], _ []arel.Term[*T]) ([]T, []any, error) {
		part := q
		part.query = page
		rows, err := part.All(ctx, db)
		return rows, nil, err
	}, visit)
}

// FindEach passes pointers into the loaded page, preserving preloaded inverses.
func (q Relation[T]) FindEach(ctx context.Context, db DB, opts BatchOptions[T], visit func(*T) error) error {
	return q.FindInBatches(ctx, db, opts, batch.Each(ctx, visit))
}

// InBatches selects cursor keys and yields a filtered relation per page.
// Keep cursor columns stable throughout the walk. UseRanges also includes
// matching rows inserted between the selected boundaries.
// Use the same transaction for selection and writes when locking rows.
func (q Relation[T]) InBatches(ctx context.Context, db DB, opts BatchOptions[T], visit func(Relation[T]) error) error {
	if visit == nil {
		return errors.New("record: missing batch visitor")
	}
	read := func(keys arel.Select[*T], width int) ([][]any, error) {
		text, args, err := keys.Build()
		if err != nil {
			return nil, err
		}
		rows, err := db.Query(ctx, text, args...)
		if err != nil {
			return nil, err
		}
		return pgx.CollectRows(rows, func(row pgx.CollectableRow) ([]any, error) { return row.Values() })
	}
	return batch.Relations(ctx, q.query, arel.PostgreSQL, q.batches, opts, read, func(target arel.Select[*T]) error {
		part := q
		part.query = target
		return visit(part)
	})
}
