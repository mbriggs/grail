package batch

import (
	"context"
	"errors"
	"math"

	"grail/arel"
)

// ReadKeys returns cursor tuples in the adapter's native parameter types.
// The result must be detached from its connection before the callback runs.
type ReadKeys[T any] func(arel.Select[T], int) ([][]any, error)

func Relations[T any](ctx context.Context, q arel.Select[T], d arel.Dialect, s *Schema[T], opts Options[T], read ReadKeys[T], visit func(arel.Select[T]) error) error {
	if visit == nil {
		return errors.New("record: missing batch visitor")
	}
	target, err := q.BatchTarget(opts.UseRanges)
	if err != nil {
		return err
	}
	slots := math.MaxInt
	if !opts.UseRanges && !q.IsNone() && !q.LimitZero() {
		_, args, err := target.BuildFor(d)
		if err != nil {
			return err
		}
		slots = ParameterLimit(d) - len(args)
	}
	return walk(ctx, q, s, opts, slots, func(page arel.Select[T], parts []part[T], n int) (int, []any, error) {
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
			if _, err := snapshot(key); err != nil {
				return 0, nil, err
			}
		}
		last := keys[len(keys)-1]
		var result arel.Select[T]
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

// ParameterLimit is the maximum bind count for the native driver.
func ParameterLimit(d arel.Dialect) int {
	if d == arel.SQLite {
		return 32766
	}
	return math.MaxUint16
}

// Reserve whole tuples for the visitor and check that the cursor can advance
// before handing out any pages. Each bound repeats all but the final column.
// LIMIT takes one slot and the initial OFFSET disappears on continuation.
func exactPageSize(size, width, slots, remaining, endpoints int) (int, error) {
	// An oversized request falls back to ordinary pages. Filling every
	// SQLite slot can spend seconds preparing a single numbered IN list.
	if capacity := slots / width; size > capacity {
		size = min(defaultSize, capacity)
	}
	if size <= 0 {
		return 0, errors.New("record: no room for a complete batch key")
	}
	if remaining < 0 || remaining > size {
		endpoints++
	}
	if 1+endpoints*(2*width-1) > slots {
		return 0, errors.New("record: insufficient parameters for batch cursor bounds")
	}
	return size, nil
}
