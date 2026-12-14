// Package cache provides shared expiring values and counters for Grail applications.
package cache

import (
	"context"
	"crypto/sha256"
	"errors"
	"time"

	"github.com/jackc/pgx/v5"
)

type Postgres struct {
	DB interface {
		Query(context.Context, string, ...any) (pgx.Rows, error)
	}
	Namespace string
	version   version
}

// Increment starts a fixed window on the first hit. The upsert serializes
// competing increments without extending an existing window. Collect a small
// batch of unrelated expired keys while here, skipping any being updated.
func (p Postgres) Increment(ctx context.Context, key string, ttl time.Duration) (int64, error) {
	return p.Add(ctx, key, 1, ttl)
}

// Decrement subtracts one without extending an existing window.
func (p Postgres) Decrement(ctx context.Context, key string, ttl time.Duration) (int64, error) {
	return p.Add(ctx, key, -1, ttl)
}

// Add adjusts a counter by a signed amount. A missing counter starts at zero.
func (p Postgres) Add(ctx context.Context, key string, amount int64, ttl time.Duration) (int64, error) {
	n, _, err := applyCounter(ctx, p, key, amount, ttl, adjustCounter)
	return n, err
}

func (p Postgres) counterKey(key string) []byte {
	digest := sha256.Sum256([]byte(key))
	counterKey := digest[:]
	if p.Namespace != "" {
		ns := sha256.Sum256([]byte(p.Namespace))
		counterKey = append(ns[:], digest[:]...)
	}
	return counterKey
}

const postgresCounterInsert = `WITH expired AS (
 SELECT key FROM grail_cache.counters
 WHERE expires_at <= statement_timestamp() AND key <> $1
 ORDER BY expires_at LIMIT 8 FOR UPDATE SKIP LOCKED
), pruned AS (
 DELETE FROM grail_cache.counters WHERE key IN (SELECT key FROM expired)
)
INSERT INTO grail_cache.counters AS c (key, value, expires_at)
VALUES ($1,$3,` + expirySQL + `)`

// ReadCounter returns a live value and whether it exists. A miss creates no window.
func (p Postgres) ReadCounter(ctx context.Context, key string) (value int64, found bool, failure error) {
	ctx, op := begin(ctx, Read, 1)
	defer op.read(&found, &failure)
	rows, err := p.DB.Query(ctx, "SELECT value FROM grail_cache.counters WHERE key=$1 AND expires_at>statement_timestamp()", p.counterKey(key))
	if err != nil {
		return 0, false, err
	}
	value, err = pgx.CollectExactlyOneRow(rows, pgx.RowTo[int64])
	if errors.Is(err, pgx.ErrNoRows) {
		return 0, false, nil
	}
	return value, err == nil, err
}

// WriteCounter replaces the value and window. A zero TTL means no expiration.
func (p Postgres) WriteCounter(ctx context.Context, key string, value int64, ttl time.Duration) error {
	_, _, err := applyCounter(ctx, p, key, value, ttl, replaceCounter)
	return err
}

// WriteCounterIfAbsent initializes a missing or expired counter atomically.
func (p Postgres) WriteCounterIfAbsent(ctx context.Context, key string, value int64, ttl time.Duration) (bool, error) {
	_, wrote, err := applyCounter(ctx, p, key, value, ttl, initializeCounter)
	return wrote, err
}

func (p Postgres) changeCounter(ctx context.Context, key string, value int64, ttl time.Duration, change counterChange) (int64, bool, error) {
	query := postgresCounterInsert
	if change == adjustCounter {
		query += ` ON CONFLICT (key) DO UPDATE SET
 value = CASE WHEN c.expires_at <= statement_timestamp() THEN excluded.value ELSE c.value + excluded.value END,
 expires_at = CASE WHEN c.expires_at <= statement_timestamp() THEN excluded.expires_at ELSE c.expires_at END`
	} else {
		query += " ON CONFLICT (key) DO UPDATE SET value=excluded.value,expires_at=excluded.expires_at"
		if change == initializeCounter {
			query += " WHERE c.expires_at<=statement_timestamp()"
		}
	}
	rows, err := p.DB.Query(ctx, query+" RETURNING value", p.counterKey(key), ttl.Microseconds(), value)
	if err != nil {
		return 0, false, err
	}
	n, err := pgx.CollectExactlyOneRow(rows, pgx.RowTo[int64])
	if change == initializeCounter && errors.Is(err, pgx.ErrNoRows) {
		return 0, false, nil
	}
	return n, err == nil, err
}

// DeleteCounter removes the counter without touching cached content.
func (p Postgres) DeleteCounter(ctx context.Context, key string) (removed bool, failure error) {
	ctx, op := begin(ctx, Delete, 1)
	defer op.changed(&removed, &failure)
	n, err := p.affected(ctx, "DELETE FROM grail_cache.counters WHERE key=$1", p.counterKey(key))
	return n == 1, err
}
