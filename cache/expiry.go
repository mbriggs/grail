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

const lockAgeVictims = `AND namespace=$1
 AND (expires_at<=statement_timestamp() OR created_at<=statement_timestamp()-$3::interval)
 AND (refresh_until IS NULL OR refresh_until<=statement_timestamp())
 ORDER BY id LIMIT $2 FOR UPDATE SKIP LOCKED`

// Probe both deadline indexes before locking. Only a complete set can be
// sorted by ID safely. On overflow walk FIFO directly, since an older ID
// can have a later deadline. ANY keeps both lookups on the primary key
// even when a generic plan overestimates the number of victims.
const pruneAge = `WITH due AS MATERIALIZED (
 (SELECT id FROM grail_cache.entries WHERE namespace=$1 AND expires_at<=statement_timestamp() ORDER BY expires_at)
 UNION ALL
 (SELECT id FROM grail_cache.entries WHERE namespace=$1 AND created_at<=statement_timestamp()-$3::interval ORDER BY created_at)
 LIMIT 1025
), sparse AS (
 SELECT id FROM grail_cache.entries WHERE (SELECT count(*) FROM due)<=1024
 AND id=ANY(ARRAY(SELECT id FROM due)) ` + lockAgeVictims + `
), dense AS (
 SELECT id FROM grail_cache.entries WHERE (SELECT count(*) FROM due)>1024 ` + lockAgeVictims + `
)
 DELETE FROM grail_cache.entries WHERE id=ANY(ARRAY(SELECT id FROM sparse UNION ALL SELECT id FROM dense))`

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

// Run starts immediately. Pass a pool-backed store's Prune method and
// cancel ctx to stop. Each batch releases the writer before the next.
func (m Maintenance) Run(ctx context.Context, prune func(context.Context, Limits, int) (int64, error)) error {
	if m.Interval <= 0 || m.MaxBatches < 0 || !m.Limits.valid(m.Batch) || prune == nil {
		return errors.New("cache: invalid maintenance configuration")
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
