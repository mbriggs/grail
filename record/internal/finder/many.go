package finder

import (
	"context"
	"errors"
	"slices"

	"github.com/mbriggs/grail/arel"
	"github.com/mbriggs/grail/record/internal/assoc"
	"github.com/mbriggs/grail/record/internal/batch"
)

// Key binds the model type to the ordered primary key components.
type Key[T any] struct{ parts []arel.Argument }

func NewKey[T any](parts ...arel.Argument) Key[T] { return Key[T]{parts: slices.Clone(parts)} }

type IndexedScan[T, D any] func(context.Context, D, string, []any, func(int, T)) error

// Many validates the entire page before populating associations. Keep the
// final slice stable so inverse pointers reference the returned rows.
func Many[T, D any](ctx context.Context, db D, q arel.Select[*T], schema *batch.Schema[T], loading assoc.Loading[T, D], input []Key[T], d arel.Dialect, missing error, scan IndexedScan[T, D]) ([]T, error) {
	key := schema.Primary()
	if len(key.Columns) == 0 {
		return nil, errors.New("record: FindMany requires a primary key")
	}
	for _, k := range input {
		if len(k.parts) != len(key.Columns) {
			return nil, errors.New("record: incomplete primary key")
		}
	}
	keys, _ := assoc.UniqueKeys(input, func(k Key[T]) []arel.Argument { return k.parts })
	query, start, count, err := q.KeyPage(len(keys))
	if err != nil {
		return nil, err
	}
	if count == 0 {
		return []T{}, EmptyError(q, d, nil)
	}
	if q.IsNone() {
		return nil, EmptyError(q, d, missing)
	}
	// Splitting an ordered query would change which records survive LIMIT
	// and OFFSET. Keep it in a single statement under the native bind limit.
	size := len(keys)
	if !q.Ordered() {
		keys = keys[start : start+count]
		size = len(keys)
		// Each group or DISTINCT ON representative needs all input keys.
		independent, pageErr := query.ReversiblePage()
		if pageErr != nil {
			return nil, pageErr
		}
		if independent && !query.Grouped() {
			size, err = assoc.KeyBatchSize(query, d, len(key.Columns))
			if err != nil {
				return nil, err
			}
		}
	}
	rows, err := readKeys(ctx, db, query, keys, key.Columns, key.Collations, size, count, q.Ordered(), d, missing, scan)
	if err != nil {
		return nil, err
	}
	if err := loading.Populate(ctx, db, rows); err != nil {
		return nil, err
	}
	return rows, nil
}

func readKeys[T, D any](ctx context.Context, db D, query arel.Select[*T], keys [][]arel.Argument, columns, collations []string, size, count int, ordered bool, d arel.Dialect, missing error, scan IndexedScan[T, D]) ([]T, error) {
	rows := make([]T, count)
	base := 0
	for chunk := range slices.Chunk(keys, size) {
		text, args, err := query.MatchKeysFor(d, "", columns, chunk, collations...)
		if err != nil {
			return nil, err
		}
		seen := make([]bool, len(chunk))
		n := 0
		duplicate := false
		err = scan(ctx, db, text, args, func(pos int, row T) {
			if seen[pos] {
				duplicate = true
				return
			}
			seen[pos] = true
			if ordered {
				pos = n
			}
			if base+pos < len(rows) {
				rows[base+pos] = row
			}
			n++
		})
		if err != nil {
			return nil, err
		}
		if duplicate || base+n > count {
			return nil, ErrTooManyRows
		}
		if !ordered && n != len(chunk) {
			return nil, missing
		}
		base += n
	}
	if base != count {
		return nil, missing
	}
	return rows, nil
}
