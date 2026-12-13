package batch

import (
	"context"
	"errors"

	"grail/arel"
)

// ReadKeys returns cursor tuples in the adapter's native parameter types.
// The result must be detached from its connection before the callback runs.
type ReadKeys[T any] func(arel.Select[T], int) ([][]any, error)

func Relations[T any](ctx context.Context, q arel.Select[T], s *Schema[T], opts Options[T], read ReadKeys[T], visit func(arel.Select[T]) error) error {
	if visit == nil {
		return errors.New("record: missing batch visitor")
	}
	target, err := q.BatchTarget(opts.UseRanges)
	if err != nil {
		return err
	}
	return walk(ctx, q, s, opts, func(page arel.Select[T], parts []part[T], n int) (int, []any, error) {
		terms := make([]arel.Term[T], len(parts))
		fields := make([]arel.Expr[T, any], len(parts))
		for i, p := range parts {
			terms[i], fields[i] = p.expr, p.expr
		}
		selection := page.Project(terms...)
		var keys [][]any
		count := 0
		// A full range needs only the last key. Fall back to a bounded
		// projection for a partial page or to preserve an initial offset.
		probe, canProbe := selection.BatchEndpoint(n)
		if opts.UseRanges && canProbe && n > 1 {
			rows, err := read(probe, len(parts))
			if err != nil {
				return 0, nil, err
			}
			if len(rows) != 0 {
				keys, count = rows, n
			}
		}
		if count == 0 {
			rows, err := read(selection, len(parts))
			if err != nil || len(rows) == 0 {
				return 0, nil, err
			}
			keys, count = rows, len(rows)
		}
		for _, key := range keys {
			if len(key) != len(parts) {
				return 0, nil, errors.New("record: incomplete batch key")
			}
			for _, v := range key {
				if v == nil {
					return 0, nil, errors.New("record: NULL batch key")
				}
			}
		}
		last := keys[len(keys)-1]
		result := target
		if opts.UseRanges {
			// The page includes the lower bound from the prior iteration.
			scope, err := page.BatchTarget(true)
			if err != nil {
				return 0, nil, err
			}
			result = scope
			if !canProbe {
				result = result.Where(bound(parts, keys[0], false, true))
			}
			result = result.Where(bound(parts, last, true, true))
		} else {
			result = target.Where(arel.InTuples(fields, keys))
		}
		return count, last, visit(result)
	})
}
