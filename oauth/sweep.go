package oauth

import (
	"context"
	"time"

	"github.com/mbriggs/grail/record"
)

const sweepSize = 500

// Sweep returns a job for the worker. Each run deletes one batch of what nobody can use: expired tokens, connections that
// ended or can't be refreshed, and clients that added themselves and weren't approved
// within a day.
//
//	job.MaintenancePoll(oauth.Sweep(db))
//
// Used codes and refresh tokens stay until they expire, so that one that comes back is
// still recognized.
func Sweep(db record.DB) func(context.Context) (count int64, more bool, err error) {
	return func(ctx context.Context) (int64, bool, error) { return sweep(ctx, db, time.Now().Unix()) }
}

func sweep(ctx context.Context, db record.DB, now int64) (count int64, more bool, err error) {
	for _, batch := range []struct {
		query string
		args  []any
	}{
		{`DELETE FROM oauth.tokens WHERE id IN (SELECT id FROM oauth.tokens WHERE refresh_expires_at<=$1 ORDER BY refresh_expires_at LIMIT $2)`, []any{now, sweepSize}},
		// A trade that wins the race changes used_at, which this checks again.
		{`DELETE FROM oauth.connections WHERE id IN (SELECT n.id FROM oauth.connections n
 WHERE n.ended_at<=$1 OR coalesce(n.used_at,n.created_at)<=$1 AND NOT EXISTS (SELECT 1 FROM oauth.tokens t WHERE t.connection_id=n.id) ORDER BY n.id LIMIT $2)
 AND (ended_at<=$1 OR coalesce(used_at,created_at)<=$1)`, []any{now - seconds(unusedLife), sweepSize}},
		// An approval that wins the race changes approved_at, which this checks again.
		{`DELETE FROM oauth.clients WHERE id IN (SELECT k.id FROM oauth.clients k WHERE k.registered AND coalesce(k.approved_at,k.created_at)<=$1
 AND NOT EXISTS (SELECT 1 FROM oauth.connections n WHERE n.client_id=k.id) ORDER BY k.id LIMIT $2) AND coalesce(approved_at,created_at)<=$1`, []any{now - seconds(unusedLife), sweepSize}},
	} {
		n, err := exec(ctx, db, batch.query, batch.args...)
		if err != nil {
			return count, false, err
		}
		count += n
		more = more || n == sweepSize
	}
	return count, more, nil
}
