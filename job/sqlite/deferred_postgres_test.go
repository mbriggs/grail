//go:build !grail_sqlite

package sqlitejob

import (
	"context"
	"fmt"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/mbriggs/grail/internal/testdb"
	"github.com/mbriggs/grail/job"
	"github.com/mbriggs/grail/record"
)

func postgresDeferred(t *testing.T, want string) {
	ctx, cancel := context.WithTimeout(t.Context(), 30*time.Second)
	defer cancel()
	db := testdb.Postgres(t, job.Migrations())
	q := deferredQueue[pgx.Tx]{
		root:   func(f func(pgx.Tx) error) error { return record.TransactionFunc(ctx, db, f) },
		nested: func(tx pgx.Tx, f func(pgx.Tx) error) error { return record.TransactionFunc(ctx, tx, f) },
		scope:  func(tx pgx.Tx) record.TransactionCallbacks { return record.Callbacks(tx) },
		bulk:   job.Queue[int]("labels").EnqueueBatch,
		priorities: func(tx pgx.Tx) string {
			var rows string
			mustOK(t, tx.QueryRow(ctx, "SELECT coalesce(string_agg(priority::text,',' ORDER BY id),'') FROM grail_jobs.pending").Scan(&rows))
			return rows
		},
		send: func(e Entry[int], hook func(int32) error) error {
			p := job.Producer[int]{Queue: "reprints", AroundEnqueue: func(ctx context.Context, _ pgx.Tx, v *Entry[int], next job.Next) error {
				if err := hook(v.Options.Priority); err != nil {
					return err
				}
				return next(ctx)
			}}
			return p.SubmitWith(ctx, db, e.Value, e.Options)
		},
		schedule: func() string {
			var queue string
			var at time.Time
			mustOK(t, db.QueryRow(ctx, "SELECT queue, available_at FROM grail_jobs.pending WHERE priority=5").Scan(&queue, &at))
			return fmt.Sprint(queue, " ", at.Unix())
		},
	}
	q.check(t, ctx, want)
}
