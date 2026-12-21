package cache

import (
	"context"
	"database/sql"
	"errors"
	"math"
	"time"
)

func (p Store) sqliteReadLocal(ctx context.Context, keys []string) (map[string]localEntry, error) {
	entries := make(map[string]localEntry)
	const query = `SELECT value,version,expires_at FROM grail_cache_entries
 WHERE namespace=? AND key=? AND expires_at>? AND value IS NOT NULL`
	scan := func(key string, row interface{ Scan(...any) error }) error {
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
		err := scan(key, p.row(ctx, query, p.Namespace, entryKey(key), sqliteNow{}))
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
