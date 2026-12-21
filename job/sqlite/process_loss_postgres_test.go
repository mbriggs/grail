//go:build !grail_sqlite

package sqlitejob

import (
	"context"
	"testing"

	"github.com/jackc/pgx/v5"
	"github.com/mbriggs/grail/internal/testdb"
	"github.com/mbriggs/grail/job"
	jobadmin "github.com/mbriggs/grail/job/admin"
	"github.com/mbriggs/grail/record/pg"
)

func postgresPrinter(t *testing.T, ctx context.Context, s job.Supervisor, opts job.Options) (context.Context, printer) {
	db := testdb.Postgres(t, job.Migrations())
	const q job.Queue[int] = "labels"
	mustOK(t, pgx.BeginFunc(ctx, db, func(tx pgx.Tx) error {
		for i := 1; i <= 3; i++ {
			if err := q.EnqueueWith(ctx, pg.WrapTx(tx), i, opts); err != nil {
				return err
			}
		}
		return nil
	}))
	return ctx, printer{
		run: func(ctx context.Context, p job.Process) error { return s.Run(ctx, db, p) },
		poll: func(ctx context.Context, h labelHandler) (bool, error) {
			poll, err := q.Handle(h).Poll(db)
			if err != nil {
				return false, err
			}
			return poll(ctx)
		},
		processes: func() ([]jobadmin.ProcessStatus, error) { return jobadmin.Processes(ctx, pg.Wrap(db)) },
		prune:     func() (int64, error) { return jobadmin.PruneProcesses(ctx, db, 1) },
		expireProcess: func() error {
			_, err := db.Exec(ctx, "UPDATE grail_jobs.processes SET expires_at=now()-interval '1 second'")
			return err
		},
		expireClaim: func() error {
			_, err := db.Exec(ctx, "UPDATE grail_jobs.pending SET available_at=now() WHERE claim_token IS NOT NULL")
			return err
		},
		stats: func() (jobadmin.Stats, error) { return q.Stats(ctx, pg.Wrap(db)) },
	}
}
