package cache

import (
	"context"
	"database/sql"
	"errors"
	"time"
)

func (p SQLite) claim(ctx context.Context, key string, token string, options FetchOptions, invalid []byte) (bool, error) {
	start := time.Now()
	now := start.UnixMicro()
	n, err := p.affected(ctx, `INSERT INTO grail_cache_entries(namespace,key,created_at,expires_at,refresh_token,refresh_until)
 VALUES(?1,?2,?3,0,?4,?5)
 ON CONFLICT(namespace,key) DO UPDATE SET refresh_token=excluded.refresh_token,refresh_until=excluded.refresh_until
 WHERE (?6 OR expires_at<=?3 OR version<>CAST(?7 AS BLOB) OR (?8 AND value=coalesce(?9,x''))) AND (refresh_until IS NULL OR refresh_until<=?3)`,
		p.Namespace, entryKey(key), now, token, deadline(now, options.Lease), options.Force, p.revision(), invalid != nil, invalid)
	// Waiting for the pool or the writer lock can consume the lease.
	// A competing publication or takeover must win over this renewal.
	if err == nil && n == 1 && time.Since(start) >= options.Lease/2 {
		n, err = p.affected(ctx, `UPDATE grail_cache_entries SET refresh_until=?
 WHERE namespace=? AND key=? AND refresh_token=?`, deadline(time.Now().UnixMicro(), options.Lease), p.Namespace, entryKey(key), token)
	}
	return n == 1, err
}

func (p SQLite) inspect(ctx context.Context, key string, options FetchOptions) (refreshState, error) {
	now := time.Now().UnixMicro()
	var state refreshState
	err := p.DB.QueryRowContext(ctx, `SELECT CASE WHEN (version IS NULL OR ?3 IS NULL OR version=CAST(?3 AS BLOB))
 AND (expires_at>?4 OR (coalesce(refresh_until>?4,0) AND expires_at>?5)) THEN value END,
 coalesce(refresh_until>?4,0), expires_at<=?4
 FROM grail_cache_entries WHERE namespace=?1 AND key=?2`, p.Namespace, entryKey(key), p.revision(), now, now-options.StaleFor.Microseconds()).Scan(&state.Value, &state.Refreshing, &state.Expired)
	if errors.Is(err, sql.ErrNoRows) {
		return refreshState{}, nil
	}
	if state.Value != nil && *state.Value == nil {
		*state.Value = []byte{}
	}
	return state, err
}

func (p SQLite) release(ctx context.Context, key string, token string) error {
	n, err := p.affected(ctx, `DELETE FROM grail_cache_entries
 WHERE namespace=? AND key=? AND refresh_token=? AND value IS NULL`, p.Namespace, entryKey(key), token)
	if err != nil || n != 0 {
		return err
	}
	_, err = p.DB.ExecContext(ctx, `UPDATE grail_cache_entries SET refresh_token=NULL,refresh_until=NULL
 WHERE namespace=? AND key=? AND refresh_token=?`, p.Namespace, entryKey(key), token)
	return err
}

func (p SQLite) publish(ctx context.Context, key string, token string, value []byte, ttl time.Duration) (bool, error) {
	n, err := p.affected(ctx, `UPDATE grail_cache_entries SET value=coalesce(?,x''),version=CAST(? AS BLOB),
 expires_at=?,refresh_token=NULL,refresh_until=NULL WHERE namespace=? AND key=? AND refresh_token=?`,
		value, p.revision(), deadline(time.Now().UnixMicro(), ttl), p.Namespace, entryKey(key), token)
	return n == 1, err
}
