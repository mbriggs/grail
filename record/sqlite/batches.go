package sqlite

import (
	"context"
	"errors"
	"slices"

	"github.com/mbriggs/grail/arel"
	"github.com/mbriggs/grail/internal/errtree"
	"github.com/mbriggs/grail/record/core"
	"github.com/mbriggs/grail/record/internal/batch"
)

// WithBatchSchema attaches immutable cursor metadata supplied by recordgen.
func (q Relation[T]) WithBatchSchema(s *core.BatchSchema[T]) Relation[T] { q.batches = s; return q }

// FindInBatches reads one page at a time and stops on the first error.
func (q Relation[T]) FindInBatches(ctx context.Context, db DB, opts core.BatchOptions[T], visit func([]T) error) error {
	return batch.Run(ctx, q.query, arel.SQLite, q.batches, opts, func(page arel.Select[*T], cursor []arel.Term[*T]) ([]T, []any, error) {
		part := q
		// Scan the cursor into interface destinations too. database/sql may
		// convert BLOBs to strings in a TEXT field, collapsing distinct keys.
		part.query = page.Project(append(slices.Clip(q.columns), cursor...)...)
		last := make([]any, len(cursor))
		dest := make([]any, len(cursor))
		for i := range last {
			dest[i] = &last[i]
		}
		rows, err := part.collect(ctx, db, part.query, scanDestinations(dest))
		return rows, last, err
	}, visit)
}

// FindEach passes pointers into the loaded page, preserving preloaded inverses.
func (q Relation[T]) FindEach(ctx context.Context, db DB, opts core.BatchOptions[T], visit func(*T) error) error {
	return q.FindInBatches(ctx, db, opts, batch.Each(ctx, visit))
}

// InBatches selects cursor keys and yields a filtered relation per page.
// Keep cursor columns stable throughout the walk. UseRanges also includes
// matching rows inserted between the selected boundaries.
func (q Relation[T]) InBatches(ctx context.Context, db DB, opts core.BatchOptions[T], visit func(Relation[T]) error) error {
	if visit == nil {
		return errors.New("record: missing batch visitor")
	}
	read := func(keys arel.Select[*T], width int) (_ [][]any, failure error) {
		text, args, err := keys.BuildFor(arel.SQLite)
		if err != nil {
			return nil, err
		}
		rows, err := db.QueryContext(ctx, text, args...)
		if err != nil {
			return nil, err
		}
		defer func() { errtree.Append(&failure, rows.Close()) }()
		var tuples [][]any
		dest := make([]any, width)
		for rows.Next() {
			key := make([]any, width)
			for i := range key {
				dest[i] = &key[i]
			}
			if err := rows.Scan(scanDestinations(dest)...); err != nil {
				return nil, err
			}
			tuples = append(tuples, key)
		}
		return tuples, rows.Err()
	}
	return batch.Relations(ctx, q.query, arel.SQLite, q.batches, opts, read, func(target arel.Select[*T]) error {
		part := q
		part.query = target
		return visit(part)
	})
}
