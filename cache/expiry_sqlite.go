package cache

import (
	"context"
	"errors"
)

const sqlitePruneAge = `DELETE FROM grail_cache_entries WHERE id IN (
 SELECT id FROM grail_cache_entries WHERE namespace=?1 AND (expires_at<=?2 OR created_at<=?2-?3)
 AND (refresh_until IS NULL OR refresh_until<=?2) ORDER BY id LIMIT ?4)`

// Prune evicts a bounded batch, preserving live leases. Each delete and
// its selection of victims run in the same SQLite write statement.
func (p Store) sqlitePrune(ctx context.Context, limits Limits, batch int) (affected int64, failure error) {
	ctx, op := begin(ctx, Prune, 0)
	defer op.removed(&affected, &failure)
	if !limits.valid(batch) {
		return 0, errors.New("cache: invalid maintenance limits")
	}
	now := sqliteNow{}
	if limits == (Limits{}) {
		return p.DB.Exec(ctx, `DELETE FROM grail_cache_entries WHERE id IN (
 SELECT id FROM grail_cache_entries WHERE namespace=?1 AND expires_at<=?2
 AND (refresh_until IS NULL OR refresh_until<=?2) ORDER BY expires_at LIMIT ?3)`, p.Namespace, now, batch)
	}
	if limits.MaxEntries == 0 && limits.MaxBytes == 0 {
		return p.DB.Exec(ctx, sqlitePruneAge, p.Namespace, now, limits.MaxAge.Microseconds(), batch)
	}
	// The writer sees a stable page. Count expired rows in the excess
	// and deduct them first. LIMIT 0 skips page selection when the
	// namespace fits. Only one page needs running byte totals.
	return p.DB.Exec(ctx, `DELETE FROM grail_cache_entries WHERE id IN (
 WITH eligible AS NOT MATERIALIZED (
 SELECT id, expires_at<=?2 OR (?3>0 AND created_at<=?2-?3) AS expired,
 CASE WHEN ?5>0 THEN length(key)+coalesce(length(value),0)+coalesce(length(version),0) END AS bytes
 FROM grail_cache_entries WHERE namespace=?1 AND (refresh_until IS NULL OR refresh_until<=?2)
 ), excess AS MATERIALIZED (
 SELECT count(*)-?4 AS entries,sum(bytes)-?5 AS bytes,max(expired) AS due FROM eligible
 ), page AS (
 SELECT id,expired,bytes FROM eligible
 ORDER BY expired DESC,id
 LIMIT (SELECT CASE WHEN due OR (?4>0 AND entries>0) OR bytes>0 THEN ?6 ELSE 0 END FROM excess)
 ), ranked AS (
 SELECT id,expired,row_number() OVER fifo AS position,
 sum(bytes) OVER (fifo ROWS BETWEEN UNBOUNDED PRECEDING AND 1 PRECEDING) AS removed
 FROM page WINDOW fifo AS (ORDER BY expired DESC,id)
 )
 SELECT id FROM ranked CROSS JOIN excess
 WHERE expired OR (?4>0 AND position<=entries) OR coalesce(removed,0)<bytes)`, p.Namespace, now, limits.MaxAge.Microseconds(), limits.MaxEntries, limits.MaxBytes, batch)
}
