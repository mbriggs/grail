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
	// Lock expired rows first. Count live excess once, then walk FIFO
	// until the rows before this one cover both deficits. Rank before
	// SKIP LOCKED so a busy victim cannot displace a newer keeper.
	return p.affected(ctx, `WITH live AS NOT MATERIALIZED (
 SELECT id,xmin AS revision,
 CASE WHEN $5::bigint>0 THEN octet_length(key)::bigint+coalesce(octet_length(value),0)+coalesce(octet_length(version),0) END AS bytes
 FROM grail_cache.entries WHERE namespace=$1 AND (refresh_until IS NULL OR refresh_until<=statement_timestamp())
 AND expires_at>statement_timestamp() AND ($3::interval=interval '0' OR created_at>statement_timestamp()-$3::interval)
 ), expired AS MATERIALIZED (
 SELECT id FROM grail_cache.entries WHERE namespace=$1 AND (refresh_until IS NULL OR refresh_until<=statement_timestamp())
 AND (expires_at<=statement_timestamp() OR ($3::interval>interval '0' AND created_at<=statement_timestamp()-$3::interval))
 ORDER BY id LIMIT $2 FOR UPDATE SKIP LOCKED
 ), excess AS MATERIALIZED (
 SELECT count(*)-$4::bigint AS entries,sum(bytes)-$5 AS bytes FROM live
 ), ranked AS (
 SELECT id,revision,row_number() OVER fifo AS position,
 sum(bytes) OVER (fifo ROWS BETWEEN UNBOUNDED PRECEDING AND 1 PRECEDING) AS removed
 FROM live WHERE (SELECT ($4>0 AND entries>0) OR bytes>0 FROM excess)
 WINDOW fifo AS (ORDER BY id)
 ), victims AS (
 SELECT e.id FROM ranked r JOIN grail_cache.entries e USING(id) CROSS JOIN excess
 WHERE e.xmin=r.revision AND (($4>0 AND r.position<=entries) OR coalesce(r.removed,0)<excess.bytes)
 ORDER BY e.id LIMIT ($2-(SELECT count(*) FROM expired)) FOR UPDATE OF e SKIP LOCKED)
 DELETE FROM grail_cache.entries WHERE id=ANY(ARRAY(SELECT id FROM expired UNION ALL SELECT id FROM victims))`, p.Namespace, batch, limits.MaxAge, limits.MaxEntries, limits.MaxBytes)
}

// Maintenance schedules bounded runs of Prune. Each run starts immediately
// after the previous interval of rest, even when the cache is still full.
type Maintenance struct {
	Limits     Limits
	Batch      int           // Maximum deletions per statement per shard.
	MaxBatches int           // Maximum statements per shard per run. Zero means one.
	Interval   time.Duration // Rest between runs.
	// Retry may report a failure and return true to try again after Interval.
	// By default any failure stops maintenance.
	Retry func(error) bool
}

// Run starts immediately. Pass a pool-backed store's Prune method and
// cancel ctx to stop. Each batch releases the writer before the next.
func (m Maintenance) Run(ctx context.Context, prune func(context.Context, Limits, int) (int64, error)) error {
	if m.Interval <= 0 || m.MaxBatches < 0 || !m.Limits.valid(m.Batch) || prune == nil {
		return errors.New("cache: invalid maintenance configuration")
	}
	for {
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
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-time.After(m.Interval):
		}
	}
}
