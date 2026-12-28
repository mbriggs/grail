package oauth

import (
	"context"
	"time"

	"github.com/mbriggs/grail/arel"
	"github.com/mbriggs/grail/record"
)

const sweepSize = 500

// Sweep returns a job for the worker. Each run deletes one batch of what nobody can use: expired tokens and secrets,
// connections that ended or can't be refreshed, and clients that added themselves or have a document,
// once a day has passed since anybody approved them and they have no connection.
//
//	job.MaintenancePoll(oauth.Sweep(db))
//
// Used codes and refresh tokens stay until they expire, so that one that comes back is
// still recognized.
func Sweep(db record.DB) func(context.Context) (count int64, more bool, err error) {
	return func(ctx context.Context) (int64, bool, error) { return sweep(ctx, db, time.Now().Unix()) }
}

func sweep(ctx context.Context, db record.DB, now int64) (count int64, more bool, err error) {
	unused := now - seconds(unusedLife)
	for _, batch := range []struct {
		table, dead string
		before      int64
	}{
		{"oauth.tokens", `SELECT d.id FROM oauth.tokens d WHERE d.refresh_expires_at<=$1 ORDER BY d.refresh_expires_at`, now},
		{"oauth.connections", `SELECT d.id FROM oauth.connections d
 WHERE d.ended_at<=$1 OR coalesce(d.used_at,d.created_at)<=$1 AND NOT EXISTS (SELECT 1 FROM oauth.tokens t WHERE t.connection_id=d.id) ORDER BY d.id`, unused},
		{"oauth.clients", `SELECT d.id FROM oauth.clients d WHERE (d.registered OR d.document) AND coalesce(d.approved_at,d.created_at)<=$1
 AND NOT EXISTS (SELECT 1 FROM oauth.connections n WHERE n.client_id=d.id) ORDER BY d.id`, unused},
		{"oauth.tokens", `SELECT d.id FROM oauth.tokens d WHERE d.connection_id IS NULL AND d.access_expires_at<=$1 ORDER BY d.access_expires_at`, now},
		{"oauth.client_secrets", `SELECT d.id FROM oauth.client_secrets d WHERE d.expires_at<=$1 ORDER BY d.expires_at`, now},
	} {
		// PostgreSQL checks a row's own columns again once it holds the row, so a trade or
		// an approval that got there first keeps it.
		dead := locking(db, batch.dead+" LIMIT $2", "d")
		if db.Dialect() != arel.SQLite {
			// Waiting here while holding other rows would deadlock with a password change,
			// which holds a user's connections one by one. The next run takes what this leaves.
			dead += " SKIP LOCKED"
		}
		n, err := exec(ctx, db, `WITH dead AS MATERIALIZED (`+dead+`) DELETE FROM `+batch.table+` WHERE id IN (SELECT id FROM dead)`, batch.before, sweepSize)
		if err != nil {
			return count, false, err
		}
		count += n
		more = more || n == sweepSize
	}
	return count, more, nil
}
