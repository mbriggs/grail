package cache

import (
	"context"
	"time"

	"github.com/jackc/pgx/v5"
)

// Stats maps each responding shard to its namespace snapshot. A single
// database uses "default". Each snapshot takes a full namespace scan.
type Stats map[string]ShardStats

type ShardStats struct {
	Entries    int64 // Stored values, including expired values.
	Expired    int64
	Refreshing int64          // Active leases, including cold loads.
	Bytes      int64          // Stored key, version and value bytes, including lease rows.
	OldestAge  *time.Duration // Nil when no values are stored.
}

// Time.Sub saturates at the duration bounds. Multiplying the database
// microseconds directly would wrap lifetimes longer than 292 years.
func durationMicros(us int64) time.Duration {
	return time.UnixMicro(us).Sub(time.Unix(0, 0))
}

func scanStats(row interface{ Scan(...any) error }) (ShardStats, error) {
	var stats ShardStats
	var micros *int64
	if err := row.Scan(&stats.Entries, &stats.Expired, &stats.Refreshing, &stats.Bytes, &micros); err != nil {
		return ShardStats{}, err
	}
	if micros != nil {
		age := durationMicros(*micros)
		stats.OldestAge = &age
	}
	return stats, nil
}

func singleStats(stats ShardStats, err error) (Stats, error) {
	if err != nil {
		return nil, err
	}
	return Stats{"default": stats}, nil
}

func (p Postgres) Stats(ctx context.Context) (Stats, error) {
	rows, err := p.DB.Query(ctx, `SELECT count(value),
 count(value) FILTER (WHERE expires_at<=statement_timestamp()),
 count(*) FILTER (WHERE refresh_until>statement_timestamp()),
 coalesce(sum(octet_length(key)::bigint+coalesce(octet_length(version),0)+coalesce(octet_length(value),0)),0)::bigint,
 (extract(epoch FROM statement_timestamp()-(min(created_at) FILTER (WHERE value IS NOT NULL)))*1000000)::bigint
 FROM grail_cache.entries WHERE namespace=$1`, p.Namespace)
	if err != nil {
		return nil, err
	}
	return singleStats(pgx.CollectExactlyOneRow(rows, func(row pgx.CollectableRow) (ShardStats, error) { return scanStats(row) }))
}

func (p SQLite) Stats(ctx context.Context) (Stats, error) {
	return singleStats(scanStats(p.DB.QueryRowContext(ctx, `SELECT count(value),
 count(value) FILTER (WHERE expires_at<=?1),
 count(*) FILTER (WHERE refresh_until>?1),
 coalesce(sum(length(key)+coalesce(length(version),0)+coalesce(length(value),0)),0),
 ?1-(min(created_at) FILTER (WHERE value IS NOT NULL))
 FROM grail_cache_entries WHERE namespace=?2`, time.Now().UnixMicro(), p.Namespace)))
}

// Stats retains successful snapshots alongside any shard errors.
func (s Sharded) Stats(ctx context.Context) (Stats, error) {
	result := make(Stats)
	err := s.visit(ctx, s.indices(), func(i int, p backendStore) error {
		stats, err := p.Stats(ctx)
		if err == nil {
			result[s.shards.names[i]] = stats["default"]
		}
		return err
	})
	return result, err
}

func (v Values[T]) Stats(ctx context.Context) (Stats, error) { return v.store.Stats(ctx) }
