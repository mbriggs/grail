package cache

import (
	"context"
	"time"
)

type counterChange uint8

const (
	adjustCounter counterChange = iota
	replaceCounter
	initializeCounter
)

type counterWriter interface {
	changeCounter(context.Context, string, int64, time.Duration, counterChange) (int64, bool, error)
}

// Report the logical operation once, after the store releases any locks.
func applyCounter(ctx context.Context, store counterWriter, key string, value int64, ttl time.Duration, change counterChange) (result int64, wrote bool, failure error) {
	kind := Write
	if change == adjustCounter {
		kind = counterKind(value)
	}
	ctx, op := begin(ctx, kind, 1)
	defer op.changed(&wrote, &failure)
	if err := validateTTL(ttl); err != nil {
		return 0, false, err
	}
	return store.changeCounter(ctx, key, value, ttl, change)
}
