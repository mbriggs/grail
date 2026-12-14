package cache

import (
	"context"
	"errors"
	"time"
)

const sqlitePruneAge = `DELETE FROM grail_cache_entries WHERE id IN (
 SELECT id FROM grail_cache_entries WHERE namespace=?1 AND (expires_at<=?2 OR created_at<=?3)
 AND (refresh_until IS NULL OR refresh_until<=?2) ORDER BY id LIMIT ?4)`

// Prune evicts a bounded batch, preserving live leases. Each delete and
// its selection of victims run in the same SQLite write statement.
func (p SQLite) Prune(ctx context.Context, limits Limits, batch int) (affected int64, failure error) {
	ctx, op := begin(ctx, Prune, 0)
	defer op.removed(&affected, &failure)
	if !limits.valid(batch) {
		return 0, errors.New("cache: invalid maintenance limits")
	}
	now := time.Now().UnixMicro()
	if limits == (Limits{}) {
		return p.affected(ctx, `DELETE FROM grail_cache_entries WHERE id IN (
 SELECT id FROM grail_cache_entries WHERE namespace=?1 AND expires_at<=?2
 AND (refresh_until IS NULL OR refresh_until<=?2) ORDER BY expires_at LIMIT ?3)`, p.Namespace, now, batch)
	}
	if limits.MaxEntries == 0 && limits.MaxBytes == 0 {
		return p.affected(ctx, sqlitePruneAge, p.Namespace, now, now-limits.MaxAge.Microseconds(), batch)
	}
	return p.affected(ctx, `DELETE FROM grail_cache_entries WHERE id IN (
 WITH candidates AS (
 SELECT id, expires_at<=?2 OR (?3>0 AND created_at<=?2-?3) AS expired,
 length(key)+coalesce(length(value),0)+coalesce(length(version),0) AS bytes
 FROM grail_cache_entries WHERE namespace=?1 AND (refresh_until IS NULL OR refresh_until<=?2)
 ), ranked AS (
 SELECT id,expired,row_number() OVER newest AS position,sum(bytes) OVER newest AS total
 FROM candidates WINDOW newest AS (ORDER BY expired,id DESC)
 )
 SELECT id FROM ranked WHERE expired OR (?4>0 AND position>?4) OR (?5>0 AND total>?5)
 ORDER BY expired DESC,id LIMIT ?6)`, p.Namespace, now, limits.MaxAge.Microseconds(), limits.MaxEntries, limits.MaxBytes, batch)
}
