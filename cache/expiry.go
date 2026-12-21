// Package cache provides shared expiring values and counters for Grail applications.
package cache

import (
	"context"
	"errors"
	"time"
)

// Limits are maintenance targets per namespace. Zero disables a limit.
// MaxBytes counts stored key, version and value lengths, excluding database overhead.
type Limits struct {
	MaxAge     time.Duration
	MaxEntries int64
	MaxBytes   int64
}

func (l Limits) valid(batch int) bool {
	return batch >= 1 && l.MaxEntries >= 0 && l.MaxBytes >= 0 && validateTTL(l.MaxAge) == nil
}

// Maintenance schedules bounded runs of Prune. Each run starts immediately
// after the previous interval of rest, even when the cache is still full.
type Maintenance struct {
	// Retry may report a failure and return true to try again after Interval.
	// By default any failure stops maintenance.
	Retry      func(error) bool
	Limits     Limits
	Batch      int           // Maximum deletions per statement per shard.
	MaxBatches int           // Maximum statements per shard per run. Zero means one.
	Interval   time.Duration // Rest between runs.
}

var ErrMaintenance = errors.New("cache: invalid maintenance configuration")

// Check validates maintenance settings before starting the worker.
func (m Maintenance) Check() error {
	if m.Interval <= 0 || m.MaxBatches < 0 || !m.Limits.valid(m.Batch) {
		return ErrMaintenance
	}
	return nil
}

// Run starts immediately. Pass a pool-backed store's Prune method and
// cancel ctx to stop. Each batch releases the writer before the next.
func (m Maintenance) Run(ctx context.Context, prune func(context.Context, Limits, int) (int64, error)) error {
	if m.Check() != nil || prune == nil {
		return ErrMaintenance
	}
	for {
		if err := m.pruneBatches(ctx, prune); err != nil {
			return err
		}
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-time.After(m.Interval):
		}
	}
}

func (m Maintenance) pruneBatches(ctx context.Context, prune func(context.Context, Limits, int) (int64, error)) error {
	for range max(1, m.MaxBatches) {
		if err := ctx.Err(); err != nil {
			return err
		}
		n, err := prune(ctx, m.Limits, m.Batch)
		if err != nil {
			if ctx.Err() != nil || m.Retry == nil || !m.Retry(err) {
				return err
			}
			break
		}
		if n < int64(m.Batch) {
			break
		}
	}
	return nil
}
