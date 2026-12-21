package record

import (
	"context"
	"errors"
	"math"

	"github.com/mbriggs/grail/arel"
	"github.com/mbriggs/grail/internal/sqlcore"
)

// pageKeyReader returns cursor tuples in the adapter's native parameter types.
// The result must be detached from its connection before the callback runs.
type pageKeyReader[T any] func(arel.Select[*T], int) ([][]any, error)

func walkRelations[T any](ctx context.Context, q arel.Select[*T], d arel.Dialect, s *BatchSchema[T], opts BatchOptions[T], read pageKeyReader[T], visit func(arel.Select[*T]) error) error {
	if visit == nil {
		return errors.New("record: missing batch visitor")
	}
	target, err := sqlcore.BatchTarget(q, opts.UseRanges)
	if err != nil {
		return err
	}
	kind := exact
	if opts.UseRanges {
		kind = ranges
	}
	return walk(ctx, q, d, s, opts, kind, func(page arel.Select[*T], parts []part[T], n, offset int) (int, []any, error) {
		terms := make([]arel.Term[*T], len(parts))
		fields := make([]arel.Expr[*T, any], len(parts))
		for i, p := range parts {
			terms[i], fields[i] = p.expr, p.expr
		}
		selection := page.Project(terms...)
		keys, count, err := pageKeys(selection, len(parts), n, opts.UseRanges && offset == 0, read)
		if err != nil || count == 0 {
			return 0, nil, err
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
		var result arel.Select[*T]
		if opts.UseRanges {
			// The page includes the lower bound from the prior iteration.
			scope, err := sqlcore.BatchTarget(page, true)
			if err != nil {
				return 0, nil, err
			}
			result = scope
			if offset != 0 {
				result = result.Where(sqlcore.BatchBound(page, keys[0], false, true))
			}
			result = result.Where(sqlcore.BatchBound(page, last, true, true))
		} else {
			result = target.Where(sqlcore.InTuples(fields, keys))
		}
		return count, last, visit(result)
	})
}

// parameterLimit is the maximum bind count for the native driver.
func parameterLimit(d arel.Dialect) int {
	if d == arel.SQLite {
		return 32766
	}
	return math.MaxUint16
}

type pageKind uint8

const (
	loadedPage pageKind = iota
	exact
	ranges
)

// each bound uses one parameter per cursor column. Start and Finish
// persist across reads. Only the first page can have an initial offset.
func (kind pageKind) pageSize(size, width, slots, remaining, endpoints int, offset bool) (int, error) {
	if kind == exact {
		// Filling every SQLite slot can spend seconds preparing one IN list.
		if capacity := slots / width; size > capacity {
			size = min(defaultSize, capacity)
		}
		if size <= 0 {
			return 0, errors.New("record: no room for a complete batch key")
		}
	}
	need := kind.parameters(size, remaining, width, offset)
	if remaining < 0 || remaining > size {
		// The next read replaces OFFSET with one strict continuation bound.
		need = max(need, width+kind.parameters(size, remaining-size, width, false))
	}
	if endpoints*width+need > slots {
		return 0, errors.New("record: insufficient parameters for batch cursor bounds")
	}
	return size, nil
}

// The key read uses LIMIT and sometimes OFFSET. A range visitor instead
// binds an inclusive upper key and, after an initial skip, a lower key.
func (kind pageKind) parameters(size, remaining, bound int, offset bool) int {
	if kind == ranges {
		if offset {
			return 2 * bound
		}
		if size > 1 && remaining != 1 {
			return max(2, bound) // endpoint probe uses LIMIT 1 OFFSET n-1
		}
		return bound
	}
	if offset {
		return 2
	}
	return 1
}

func pageKeys[T any](selection arel.Select[*T], width, n int, useRanges bool, read pageKeyReader[T]) ([][]any, int, error) {
	var keys [][]any
	count := 0
	// A full range needs only the last key. Fall back to a bounded
	// projection for a partial page or to preserve an initial offset.
	if useRanges && n > 1 {
		probe := selection.Limit(1).Offset(n - 1)
		rows, err := read(probe, width)
		if err != nil {
			return nil, 0, err
		}
		if len(rows) != 0 {
			keys, count = rows, n
		}
	}
	if count == 0 {
		rows, err := read(selection, width)
		if err != nil || len(rows) == 0 {
			return nil, 0, err
		}
		keys, count = rows, len(rows)
	}
	return keys, count, nil
}
