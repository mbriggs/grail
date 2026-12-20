package cache

import (
	"context"
	"errors"
	"time"
)

// WriteOptions controls one FetchWith publication. Only use it during the
// loader call. Settings never change the lookup, lease or store defaults.
type WriteOptions struct {
	at       *time.Time
	revision version
	ttl      time.Duration
}

// TTL returns the relative lifetime, or zero for a deadline or no expiry.
func (w WriteOptions) TTL() time.Duration { return w.ttl }

// Deadline returns the absolute expiry if set.
func (w WriteOptions) Deadline() (time.Time, bool) {
	if w.at == nil {
		return time.Time{}, false
	}
	return *w.at, true
}

// Version returns the revision and distinguishes an explicit empty version.
func (w WriteOptions) Version() (string, bool) { return w.revision.value, w.revision.present }

// ExpiresIn replaces any absolute deadline. Zero removes expiry.
func (w *WriteOptions) ExpiresIn(ttl time.Duration) {
	w.ttl, w.at = ttl, nil
}

// ExpiresAt replaces the TTL with a fixed instant, rounded down to database
// microseconds. A deadline that has passed produces an expired entry.
func (w *WriteOptions) ExpiresAt(at time.Time) {
	at = at.UTC().Truncate(time.Microsecond)
	w.ttl, w.at = 0, &at
}

// SetVersion replaces the store's revision for this write, even when empty.
func (w *WriteOptions) SetVersion(v string) { w.revision = version{v, true} }

func (w WriteOptions) validate() error {
	if w.at != nil && (w.at.IsZero() || w.at.Year() < 1 || w.at.Year() > 9999) {
		return errors.New("cache: invalid absolute expiry")
	}
	return validateTTL(w.ttl)
}

type loader[T any] func(context.Context, *WriteOptions) (T, error)

func fixed[T any](load func(context.Context) (T, error)) loader[T] {
	if load == nil {
		return nil
	}
	return func(ctx context.Context, _ *WriteOptions) (T, error) { return load(ctx) }
}
