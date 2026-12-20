package cache

import (
	"context"
	"crypto/sha256"
	"database/sql"
	"errors"
	"time"

	"github.com/mbriggs/grail/internal/sqlrow"
)

func (p SQLite) Increment(ctx context.Context, key string, ttl time.Duration) (int64, error) {
	return p.Add(ctx, key, 1, ttl)
}

func (p SQLite) Decrement(ctx context.Context, key string, ttl time.Duration) (int64, error) {
	return p.Add(ctx, key, -1, ttl)
}

// Add serializes counter updates with SQLite's single writer. STRICT rejects
// integer overflow, which would otherwise silently promote the result to REAL.
func (p SQLite) Add(ctx context.Context, key string, amount int64, ttl time.Duration) (int64, error) {
	n, _, err := applyCounter(ctx, p, key, amount, ttl, adjustCounter)
	return n, err
}

func (p SQLite) ReadCounter(ctx context.Context, key string) (value int64, found bool, failure error) {
	ctx, op := begin(ctx, Read, 1)
	defer op.read(&found, &failure)
	digest := sha256.Sum256([]byte(key))
	err := p.DB.QueryRowContext(ctx, `SELECT value FROM grail_cache_counters
 WHERE namespace=? AND key=? AND expires_at>?`, p.Namespace, digest[:], sqliteNow{}).Scan(&value)
	if errors.Is(err, sql.ErrNoRows) {
		return 0, false, nil
	}
	return value, err == nil, err
}

func (p SQLite) WriteCounter(ctx context.Context, key string, value int64, ttl time.Duration) error {
	_, _, err := applyCounter(ctx, p, key, value, ttl, replaceCounter)
	return err
}

func (p SQLite) WriteCounterIfAbsent(ctx context.Context, key string, value int64, ttl time.Duration) (bool, error) {
	_, wrote, err := applyCounter(ctx, p, key, value, ttl, initializeCounter)
	return wrote, err
}

func (p SQLite) DeleteCounter(ctx context.Context, key string) (removed bool, failure error) {
	ctx, op := begin(ctx, Delete, 1)
	defer op.changed(&removed, &failure)
	digest := sha256.Sum256([]byte(key))
	n, err := p.affected(ctx, "DELETE FROM grail_cache_counters WHERE namespace=? AND key=?", p.Namespace, digest[:])
	return n == 1, err
}

func (p SQLite) changeCounter(ctx context.Context, key string, amount int64, ttl time.Duration, change counterChange) (_ int64, _ bool, failure error) {
	digest := sha256.Sum256([]byte(key))
	tx, err := p.DB.BeginTx(ctx, nil)
	if err != nil {
		return 0, false, err
	}
	defer sqlrow.Rollback(tx, &failure)
	_, err = tx.ExecContext(ctx, `DELETE FROM grail_cache_counters WHERE (namespace,key) IN
 (SELECT namespace,key FROM grail_cache_counters WHERE expires_at<=? ORDER BY expires_at LIMIT 8)`, sqliteNow{})
	if err != nil {
		return 0, false, err
	}
	var result int64
	err = tx.QueryRowContext(ctx, `INSERT INTO grail_cache_counters(namespace,key,value,expires_at)
 VALUES(?3,?4,?5,`+sqliteExpiry+`) ON CONFLICT(namespace,key) DO UPDATE SET
 value=CASE WHEN ?6 OR expires_at<=?1 THEN excluded.value ELSE value+excluded.value END,
 expires_at=CASE WHEN ?6 OR expires_at<=?1 THEN excluded.expires_at ELSE expires_at END
 WHERE NOT ?7 OR expires_at<=?1 RETURNING value`, sqliteNow{}, ttl.Microseconds(), p.Namespace, digest[:], amount, change != adjustCounter, change == initializeCounter).Scan(&result)
	if errors.Is(err, sql.ErrNoRows) {
		return 0, false, tx.Commit()
	}
	if err != nil {
		return 0, false, err
	}
	if err = tx.Commit(); err != nil {
		return 0, false, err
	}
	return result, true, nil
}
