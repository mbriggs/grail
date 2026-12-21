package record

import (
	"context"
	"errors"
	"slices"

	"github.com/mbriggs/grail/arel"

	engine "github.com/mbriggs/grail/record/internal/core"
)

// WithBatchSchema attaches immutable cursor metadata supplied by recordgen.
func (q Relation[T]) WithBatchSchema(s *BatchSchema[T]) Relation[T] { q.batches = s; return q }

// FindInBatches reads one page at a time and stops on the first error.
func (q Relation[T]) FindInBatches(ctx context.Context, db DB, opts BatchOptions[T], visit func([]T) error) error {
	if db != nil && db.Dialect() != q.dialect {
		return ErrDialectMismatch
	}
	return engine.Run(ctx, q.query, q.dialect, q.batches, opts, func(page arel.Select[*T], cursor []arel.Term[*T]) ([]T, []any, error) {
		part := q
		// Scan the cursor into interface destinations too. database/sql may
		// convert BLOBs to strings in a TEXT field, collapsing distinct keys.
		part.query = page.Project(append(slices.Clip(q.columns), cursor...)...)
		last := make([]any, len(cursor))
		dest := make([]any, len(cursor))
		for i := range last {
			dest[i] = &last[i]
		}
		rows, err := part.collect(ctx, db, part.query, dest)
		return rows, last, err
	}, visit)
}

// FindEach passes pointers into the loaded page, preserving preloaded inverses.
func (q Relation[T]) FindEach(ctx context.Context, db DB, opts BatchOptions[T], visit func(*T) error) error {
	return q.FindInBatches(ctx, db, opts, engine.Each(ctx, visit))
}

// InBatches selects cursor keys and yields a filtered relation per page.
// Keep cursor columns stable throughout the walk. UseRanges also includes
// matching rows inserted between the selected boundaries.
func (q Relation[T]) InBatches(ctx context.Context, db DB, opts BatchOptions[T], visit func(Relation[T]) error) error {
	if db != nil && db.Dialect() != q.dialect {
		return ErrDialectMismatch
	}
	if visit == nil {
		return errors.New("record: missing batch visitor")
	}
	read := func(keys arel.Select[*T], width int) ([][]any, error) {
		text, args, err := keys.BuildFor(q.dialect)
		if err != nil {
			return nil, err
		}
		dest := make([]any, width)
		return Collect(ctx, db, text, args, func(row Scanner) ([]any, error) {
			key := make([]any, width)
			for i := range key {
				dest[i] = &key[i]
			}
			return key, row.Scan(dest...)
		})

	}
	return engine.Relations(ctx, q.query, q.dialect, q.batches, opts, read, func(target arel.Select[*T]) error {
		part := q
		part.query = target
		return visit(part)
	})
}
