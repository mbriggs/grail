package cache

import (
	"context"
	"database/sql"
	"errors"
	"math"
	"time"
)

// The server supplies remaining lifetime so skew between the application
// and PostgreSQL cannot extend an entry. Start before the round trip.
func (p Postgres) readLocal(ctx context.Context, keys []string) (map[string]localEntry, error) {
	encoded := make([][]byte, len(keys))
	for i, key := range keys {
		encoded[i] = entryKey(key)
	}
	start := time.Now()
	rows, err := p.DB.Query(ctx, `SELECT i.n,e.value,e.version,
 CASE WHEN isfinite(e.expires_at) THEN (extract(epoch FROM e.expires_at-statement_timestamp())*1000000)::bigint END
 FROM unnest($2::bytea[]) WITH ORDINALITY i(k,n)
 JOIN grail_cache.entries e ON e.namespace=$1 AND e.key=i.k
 WHERE e.expires_at>statement_timestamp() AND e.value IS NOT NULL`, p.Namespace, encoded)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	entries := make(map[string]localEntry)
	for rows.Next() {
		var index int
		var value []byte
		var revision *[]byte
		var micros *int64
		if err := rows.Scan(&index, &value, &revision, &micros); err != nil {
			return nil, err
		}
		e := localEntry{data: string(value)}
		if revision != nil {
			e.version = version{string(*revision), true}
		}
		if micros != nil {
			e.expires = start.Add(durationMicros(*micros))
		}
		entries[keys[index-1]] = e
	}
	return entries, rows.Err()
}

func (p SQLite) readLocal(ctx context.Context, keys []string) (map[string]localEntry, error) {
	entries := make(map[string]localEntry)
	const query = `SELECT value,version,expires_at FROM grail_cache_entries
 WHERE namespace=? AND key=? AND expires_at>? AND value IS NOT NULL`
	scan := func(key string, row *sql.Row) error {
		var data []byte
		var revision *[]byte
		var until int64
		err := row.Scan(&data, &revision, &until)
		if errors.Is(err, sql.ErrNoRows) {
			return nil
		}
		if err != nil {
			return err
		}
		e := localEntry{data: string(data)}
		if revision != nil {
			e.version = version{string(*revision), true}
		}
		if until != math.MaxInt64 {
			e.expires = time.UnixMicro(until)
		}
		entries[key] = e
		return nil
	}
	if len(keys) == 1 {
		key := keys[0]
		err := scan(key, p.DB.QueryRowContext(ctx, query, p.Namespace, entryKey(key), sqliteNow{}))
		return entries, err
	}
	err := p.batch(ctx, &sql.TxOptions{ReadOnly: true}, query, func(stmt *sql.Stmt) error {
		now := time.Now().UnixMicro()
		for _, key := range keys {
			//grail:ignore query-in-loop Reuse one prepared statement in the same SQLite read transaction.
			if err := scan(key, stmt.QueryRowContext(ctx, p.Namespace, entryKey(key), now)); err != nil {
				return err
			}
		}
		return nil
	})
	return entries, err
}
