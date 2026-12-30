package job

import (
	"context"
	"testing"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/mbriggs/grail/internal/jobrun"
	"github.com/mbriggs/grail/internal/testcases"
	"github.com/mbriggs/grail/internal/testdb"
	jobadmin "github.com/mbriggs/grail/job/admin"
	"github.com/mbriggs/grail/record"
	"github.com/mbriggs/grail/record/pg"
)

// Cleanup that waits for a row while it holds others can deadlock with the transaction that
// has it. Hold one of three rows, and the rest must go without waiting.
func TestCleanupWaitsForNobody(t *testing.T) {
	t.Parallel()
	const runs = `INSERT INTO grail_jobs.recurring_executions SELECT 'gone',now()-n*interval '1 day',n FROM generate_series(1,3) n`
	cases := []struct {
		name, setup, table, where string
		act                       func(context.Context, *testing.T, record.DB) error
	}{
		{"runs", runs, "recurring_executions", "true", func(ctx context.Context, _ *testing.T, db record.DB) error {
			_, _, err := jobrun.ClearRuns(ctx, db, jobrun.RunMark{}, time.Now(), 100)
			return err
		}},
		{"recurring", runs, "recurring_executions", "true", func(ctx context.Context, _ *testing.T, db record.DB) error {
			_, err := jobadmin.ClearRecurring(ctx, db, time.Now(), 100)
			return err
		}},
		{"batches", `INSERT INTO grail_jobs.batches(description,metadata,started_at,finished_at) SELECT '','{}',now(),now()-interval '1 day' FROM generate_series(1,3)`,
			"batches", "true", func(ctx context.Context, _ *testing.T, db record.DB) error {
				_, err := jobadmin.ClearBatches(ctx, db, time.Now(), 100)
				return err
			}},
		// The job leaves its own success, so of the three old ones only the locked one may stay.
		{"successes", `INSERT INTO grail_jobs.recurring_tasks(task_key,schedule,queue,payload,priority,next_at,dynamic,discard_on_conflict) VALUES('daily','0 4 * * *','lanes','""',0,now(),true,false);
 INSERT INTO grail_jobs.task_successes SELECT id,now()-n*interval '1 day',-n FROM grail_jobs.recurring_tasks,generate_series(1,3) n;
 INSERT INTO grail_jobs.pending(queue,payload,task_id) SELECT 'lanes','""',id FROM grail_jobs.recurring_tasks`,
			"task_successes", "job_id<0", finishOne},
		{"turns", `INSERT INTO grail_jobs.pending(queue,payload,concurrency_key,concurrency_limit,reservation_duration) SELECT 'lanes','""',sha256('k'),1,interval '1 minute' FROM generate_series(1,4);
 UPDATE grail_jobs.pending SET lost_turn=true WHERE slot IS NULL`,
			"pending", "lost_turn", finishOne},
	}
	runCase := testcases.Expect(t, len(cases))
	for _, c := range cases {
		runCase(c.name, func(t *testing.T) {
			t.Parallel()
			db := testdb.Postgres(t, Migrations())
			ctx, cancel := context.WithTimeout(t.Context(), 30*time.Second)
			defer cancel()
			_, err := db.Exec(ctx, c.setup)
			check(t, err)
			count := func(want int) {
				t.Helper()
				var n int
				check(t, db.QueryRow(ctx, "SELECT count(*) FROM grail_jobs."+c.table+" WHERE "+c.where).Scan(&n))
				if n != want {
					t.Fatalf("%d rows, want %d", n, want)
				}
			}
			count(3)
			holder, err := db.Begin(ctx)
			check(t, err)
			defer testdb.Rollback(t, holder)
			_, err = holder.Exec(ctx, "SELECT FROM grail_jobs."+c.table+" WHERE "+c.where+" LIMIT 1 FOR UPDATE")
			check(t, err)
			// A statement that waits for the row fails here instead of at the deadline.
			config := db.Config()
			config.ConnConfig.RuntimeParams["lock_timeout"] = "2s"
			impatient, err := pgxpool.NewWithConfig(ctx, config)
			check(t, err)
			defer impatient.Close()
			check(t, c.act(ctx, t, pg.Wrap(impatient)))
			count(1)
		})
	}
}

func finishOne(ctx context.Context, t *testing.T, db record.DB) error {
	t.Helper()
	poll, err := lanes.HandleTx(func(context.Context, record.Tx, int64, string) error { return nil }).Poll(db)
	if err != nil {
		return err
	}
	if ok, err := poll(ctx); !ok || err != nil {
		t.Error("no job finished", err)
	}
	return nil
}
