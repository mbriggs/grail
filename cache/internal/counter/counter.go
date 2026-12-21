// Package counter shares fixed-window operations and reporting between
// the process-local and database caches.
package counter

import (
	"context"
	"errors"
	"time"
)

type Change uint8

const (
	Adjust Change = iota
	Replace
	Initialize
)

func ValidateTTL(ttl time.Duration) error {
	if ttl < 0 || (ttl > 0 && ttl < time.Microsecond) {
		return errors.New("cache: expiry must be zero or at least a microsecond")
	}
	return nil
}

func (change Change) Kind(amount int64) string {
	if change != Adjust {
		return "write"
	}
	if amount < 0 {
		return "decrement"
	}
	return "increment"
}

// Key carries the cache observer without making memory depend on the database package.
type Key struct{}

type observer interface {
	Counter(context.Context, string, time.Time, bool, error)
}

func Report(ctx context.Context, kind string) func(*bool, *error) {
	o, _ := ctx.Value(Key{}).(observer)
	if o == nil {
		return func(*bool, *error) {}
	}
	start := time.Now()
	return func(changed *bool, err *error) { o.Counter(ctx, kind, start, *changed, *err) }
}
