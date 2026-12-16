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

// Prune removes up to batch expired entries, then the oldest excess entries.
// Active loaders are protected. Concurrent sweepers skip locked rows.
func (p Postgres) Prune(ctx context.Context, limits Limits, batch int) (affected int64, failure error) {
	ctx, op := begin(ctx, Prune, 0)
	defer op.removed(&affected, &failure)
	if !limits.valid(batch) {
		return 0, errors.New("cache: invalid maintenance limits")
	}
	// Keep the common TTL-only path indexable and avoid computing window
	// functions over the namespace unless capacity limits are enabled.
	if limits == (Limits{}) {
		return p.affected(ctx, `WITH victims AS (
 SELECT id FROM grail_cache.entries WHERE namespace=$1 AND expires_at<=statement_timestamp()
 AND (refresh_until IS NULL OR refresh_until<=statement_timestamp())
 ORDER BY expires_at LIMIT $2 FOR UPDATE SKIP LOCKED)
 DELETE FROM grail_cache.entries USING victims WHERE entries.id=victims.id`, p.Namespace, batch)
	}
	if limits.MaxEntries == 0 && limits.MaxBytes == 0 {
		return p.affected(ctx, pruneAge, p.Namespace, batch, limits.MaxAge)
	}
	return p.affected(ctx, `WITH candidates AS (
 SELECT id,xmin AS revision,expires_at<=statement_timestamp() OR ($3::interval>interval '0' AND created_at<=statement_timestamp()-$3::interval) AS expired,
 octet_length(key)::bigint+coalesce(octet_length(value),0)+coalesce(octet_length(version),0) AS bytes
 FROM grail_cache.entries WHERE namespace=$1 AND (refresh_until IS NULL OR refresh_until<=statement_timestamp())
 ), ranked AS (
 SELECT id,revision,expired,row_number() OVER newest AS position,sum(bytes) OVER newest AS total
 FROM candidates WINDOW newest AS (ORDER BY expired,id DESC)
 ), victims AS (
 SELECT e.id FROM grail_cache.entries e JOIN ranked r USING(id)
 WHERE e.xmin=r.revision AND (r.expired OR ($4::bigint>0 AND r.position>$4) OR ($5::bigint>0 AND r.total>$5))
 AND (e.refresh_until IS NULL OR e.refresh_until<=statement_timestamp())
 ORDER BY r.expired DESC,e.id LIMIT $2 FOR UPDATE OF e SKIP LOCKED)
 DELETE FROM grail_cache.entries USING victims WHERE entries.id=victims.id`, p.Namespace, batch, limits.MaxAge, limits.MaxEntries, limits.MaxBytes)
}

// Maintain runs one bounded sweep immediately and on each tick until canceled.
// Run it in a caller-owned goroutine with a pool.
func (p Postgres) Maintain(ctx context.Context, limits Limits, batch int, interval time.Duration) error {
	return maintain(ctx, limits, batch, interval, p.Prune)
}

func (p SQLite) Maintain(ctx context.Context, limits Limits, batch int, interval time.Duration) error {
	return maintain(ctx, limits, batch, interval, p.Prune)
}

func maintain(ctx context.Context, limits Limits, batch int, interval time.Duration, prune func(context.Context, Limits, int) (int64, error)) error {
	if interval <= 0 {
		return errors.New("cache: maintenance interval must be positive")
	}
	ticker := time.NewTicker(interval)
	defer ticker.Stop()
	for {
		if _, err := prune(ctx, limits, batch); err != nil {
			return err
		}
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-ticker.C:
		}
	}
}
