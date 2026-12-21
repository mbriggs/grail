package cache

import (
	"context"
	"crypto/sha256"
	"database/sql"
	"errors"
	"time"

	"github.com/mbriggs/grail/cache/internal/counter"
	"github.com/mbriggs/grail/record"
)

func (p Store) sqliteReadCounter(ctx context.Context, key string) (value int64, found bool, failure error) {
	ctx, op := begin(ctx, Read, 1)
	defer op.read(&found, &failure)
	digest := sha256.Sum256([]byte(key))
	err := p.row(ctx, `SELECT value FROM grail_cache_counters
 WHERE namespace=? AND key=? AND expires_at>?`, p.Namespace, digest[:], sqliteNow{}).Scan(&value)
	if errors.Is(err, sql.ErrNoRows) {
		return 0, false, nil
	}
	return value, err == nil, err
}

func (p Store) sqliteDeleteCounter(ctx context.Context, key string) (removed bool, failure error) {
	ctx, op := begin(ctx, Delete, 1)
	defer op.changed(&removed, &failure)
	digest := sha256.Sum256([]byte(key))
	n, err := p.DB.Exec(ctx, "DELETE FROM grail_cache_counters WHERE namespace=? AND key=?", p.Namespace, digest[:])
	return n == 1, err
}

func (p Store) sqliteChangeCounter(ctx context.Context, key string, amount int64, ttl time.Duration, change counter.Change) (int64, bool, error) {
	digest := sha256.Sum256([]byte(key))
	var result int64
	var wrote bool
	err := p.DB.Transaction(ctx, func(tx record.Tx) error {
		_, err := tx.Exec(ctx, `DELETE FROM grail_cache_counters WHERE (namespace,key) IN
 (SELECT namespace,key FROM grail_cache_counters WHERE expires_at<=? ORDER BY expires_at LIMIT 8)`, sqliteNow{})
		if err != nil {
			return err
		}
		err = record.ScanRow(ctx, tx, `INSERT INTO grail_cache_counters(namespace,key,value,expires_at)
 VALUES(?3,?4,?5,`+sqliteExpiry+`) ON CONFLICT(namespace,key) DO UPDATE SET
 value=CASE WHEN ?6 OR expires_at<=?1 THEN excluded.value ELSE value+excluded.value END,
 expires_at=CASE WHEN ?6 OR expires_at<=?1 THEN excluded.expires_at ELSE expires_at END
 WHERE NOT ?7 OR expires_at<=?1 RETURNING value`, []any{sqliteNow{}, ttl.Microseconds(), p.Namespace, digest[:], amount, change != counter.Adjust, change == counter.Initialize}, &result)
		if errors.Is(err, sql.ErrNoRows) {
			return nil
		}
		wrote = err == nil
		return err
	})
	if err != nil {
		return 0, false, err
	}
	return result, wrote, nil
}
