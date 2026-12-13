package assoc

import (
	"fmt"
	"math"

	"grail/arel"
)

// KeyBatchSize counts parameters after compilation. A predicate can share a
// slot with an order expression, and through joins can bind their own values.
// MatchKeysFor adds exactly one slot per key component to this scope.
func KeyBatchSize[T any](q arel.Select[T], d arel.Dialect, width int) (int, error) {
	_, args, err := q.BuildFor(d)
	if err != nil {
		return 0, err
	}
	return keyCapacity(d, width, len(args))
}

func keyCapacity(d arel.Dialect, width, fixed int) (int, error) {
	target, limit := 8192, math.MaxUint16 // pgx extended query protocol
	if d == arel.SQLite {
		target, limit = 900, 32766 // modernc SQLite default variable limit
	}
	// A large filter must not turn one batch into one query per owner.
	// Retain half the normal key capacity unless the engine needs the space.
	available := min(limit-fixed, max(target-fixed, target/2, width))
	if width <= 0 || available < width {
		return 0, fmt.Errorf("record: cannot fit a %d-column key alongside %d scope parameters (limit %d)", width, fixed, limit)
	}
	return available / width, nil
}
