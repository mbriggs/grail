//go:build !grail_sqlite

package job_test

import (
	"context"
	"fmt"
	"testing"

	fixtures "github.com/mbriggs/grail/internal/testdb"
	"github.com/mbriggs/grail/job"
	jobadmin "github.com/mbriggs/grail/job/admin"
	"github.com/mbriggs/grail/record/pg"
)

func postgresCapacity(t *testing.T) capacityStore {
	db := fixtures.Postgres(t, job.Migrations())
	const queue job.Queue[int] = "shared"
	runner := job.Runner[int]{Queue: queue, Rules: []job.Rule[int]{{Name: "park", Attempts: 1, Match: func(error) bool { return true }}}}
	return capacityStore{
		enqueue: func(ctx context.Context, n int, opts job.Options) error {
			return queue.SubmitWith(ctx, pg.Wrap(db), n, opts)
		},
		run: func(ctx context.Context, handle func(context.Context, int64, int) error) (bool, error) {
			return pollOne(ctx, db, runner.Handle(handle))
		},
		retry: func(ctx context.Context) (bool, error) {
			failures, err := queue.Failures(ctx, pg.Wrap(db), 0, 1)
			if err != nil || len(failures) == 0 {
				return false, err
			}
			n, err := queue.Retry(ctx, db, failures[0].ID)
			return n == 1, err
		},
		stats: func(ctx context.Context) (jobadmin.Stats, error) { return queue.Stats(ctx, pg.Wrap(db)) },
		reset: func(ctx context.Context) error {
			if _, err := db.Exec(ctx, "DELETE FROM grail_jobs.pending"); err != nil {
				return err
			}
			var keys int
			if err := db.QueryRow(ctx, "SELECT count(*) FROM grail_jobs.key_limits").Scan(&keys); err != nil {
				return err
			}
			if keys != 0 {
				return fmt.Errorf("orphaned keys: %d", keys)
			}
			return nil
		},
	}
}
