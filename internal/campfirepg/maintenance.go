package main

import (
	"context"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/mbriggs/grail/cable"
	"github.com/mbriggs/grail/internal/campfirepg/chat"
	"github.com/mbriggs/grail/job"
)

const trimCable job.Queue[struct{}] = "campfire.trim_cable"

func maintenance() (job.Scheduler, error) {
	verify, err := chat.VerificationCleanupTask()
	if err != nil {
		return job.Scheduler{}, err
	}
	trim, err := job.Recurring("trim_cable", "every 5 minutes", trimCable, struct{}{}, job.Options{Priority: 10})
	if err != nil {
		return job.Scheduler{}, err
	}
	producer := job.Producer[struct{}]{Queue: trimCable, AroundEnqueue: whenTrimDue}
	return job.Scheduler{Static: []job.Task{verify, trim}, Producers: []job.ScheduledProducer{producer.Scheduled()}, Concurrency: 2}, nil
}

// Both expiry columns are indexed. Avoid a job and its history row when
// there is nothing to remove, including during scheduler catch-up.
func whenTrimDue(ctx context.Context, tx pgx.Tx, _ *job.Entry[struct{}], next job.Next) error {
	var due bool
	err := tx.QueryRow(ctx, `SELECT EXISTS(SELECT FROM room_connections WHERE expires_at<=now())
 OR EXISTS(SELECT FROM grail_cable.messages WHERE created_at<now()-interval '24 hours')`).Scan(&due)
	if err != nil || !due {
		return err
	}
	return next(ctx)
}

func trimHandler() job.Handler {
	return job.Runner[struct{}]{Queue: trimCable}.HandleTx(func(ctx context.Context, tx pgx.Tx, _ int64, _ struct{}) error {
		expired, err := tx.Exec(ctx, `DELETE FROM room_connections WHERE id IN
 (SELECT id FROM room_connections WHERE expires_at<=statement_timestamp()
 ORDER BY expires_at LIMIT 500 FOR UPDATE SKIP LOCKED)`)
		if err != nil {
			return err
		}
		removed, err := (cable.Postgres{DB: tx}).TrimOlderThan(ctx, 24*time.Hour, 500)
		if err == nil && (removed == 500 || expired.RowsAffected() == 500) {
			return trimCable.EnqueueWith(ctx, tx, struct{}{}, job.Options{Priority: 10})
		}
		return err
	})
}
