package assoc

import (
	"fmt"

	"github.com/mbriggs/grail/arel"
	"github.com/mbriggs/grail/record/internal/batch"
)

// KeyBatchSize counts parameters after compilation. A predicate can share a
// slot with an order expression, and through joins can bind their own values.
// MatchKeysFor adds exactly one slot per key component to this scope.
func KeyBatchSize[T any](q arel.Select[*T], d arel.Dialect, width int) (int, error) {
	_, args, err := q.BuildFor(d)
	if err != nil {
		return 0, err
	}
	return keyCapacity(d, width, len(args))
}

func keyCapacity(d arel.Dialect, width, fixed int) (int, error) {
	target, limit := 8192, batch.ParameterLimit(d)
	if d == arel.SQLite {
		target = 900
	}
	// A large filter must not turn one batch into one query per owner.
	// Retain half the normal key capacity unless the engine needs the space.
	available := min(limit-fixed, max(target-fixed, target/2, width))
	if width <= 0 || available < width {
		return 0, fmt.Errorf("record: cannot fit a %d-column key alongside %d scope parameters (limit %d)", width, fixed, limit)
	}
	return available / width, nil
}
