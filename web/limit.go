package web

import (
	"context"
	"errors"
	"time"
)

// Counter increments a key without renewing its original expiry.
type Counter interface {
	Increment(context.Context, string, time.Duration) (int64, error)
}

type RateLimit struct {
	Scope  string
	Max    int64
	Within time.Duration
}

// CounterKey identifies the shared counter for inspection or explicit reset.
// Treat it as sensitive because it contains the subject, such as an email address.
func (l RateLimit) CounterKey(key string) string { return l.Scope + "\x00" + key }

func (l RateLimit) Allow(ctx context.Context, c Counter, key string) (bool, error) {
	if l.Within < time.Microsecond {
		return false, errors.New("web: rate limit window must be at least one microsecond")
	}
	n, err := c.Increment(ctx, l.CounterKey(key), l.Within)
	return err == nil && n <= l.Max, err
}
