//go:build !grail_sqlite

package job

import (
	"context"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/mbriggs/grail/internal/testdb"
	"github.com/mbriggs/grail/record/pg"
)

// Neither an endless supply of retries nor new arrivals may keep an
// older eligible callback waiting. Fix the ages instead of sleeping.
func TestCallbackRecoveryOrder(t *testing.T) {
	for _, mode := range []string{"producer", "sweep"} {
		t.Run(mode, func(t *testing.T) {
			t.Parallel()
			db := testdb.Postgres(t, Migrations())
			ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
			defer cancel()
			producer := mode == "producer"
			const q Queue[BatchResult] = "finish"
			if !producer {
				_, err := db.Exec(ctx, "ALTER TABLE grail_jobs.pending ADD CONSTRAINT reject_finish CHECK(queue<>'finish')")
				check(t, err)
			}
			// Two retries, interleaved with two first attempts. In the sweep
			// case clearing callback_attempt simulates a manual reset.
			var ids []BatchID
			for _, age := range []struct{ start, attempt int }{{8, 2}, {5, 0}, {7, 4}, {3, 0}} {
				id, err := StartBatch(ctx, pg.Wrap(db), BatchOptions{OnFinish: BatchCallback{Queue: q, RequireProducer: producer}}, nil)
				check(t, err)
				_, err = db.Exec(ctx, `UPDATE grail_jobs.batches SET
       started_at=now()-make_interval(mins=>$2),
       callback_attempt=now()-make_interval(mins=>nullif($3::int,0)) WHERE id=$1`, id, age.start, age.attempt)
				check(t, err)
				ids = append(ids, id)
			}
			if !producer {
				_, err := db.Exec(ctx, "ALTER TABLE grail_jobs.pending DROP CONSTRAINT reject_finish")
				check(t, err)
			}
			lock, err := db.Begin(ctx)
			check(t, err)
			defer testdb.Rollback(t, lock)
			_, err = lock.Exec(ctx, "SELECT id FROM grail_jobs.batches WHERE id=$1 FOR UPDATE", ids[1])
			check(t, err)
			poll := mustBatchCallbacks(t, db, ForCallbacks(Producer[BatchResult]{Queue: q}))
			for i := range len(ids) + 1 {
				if i == 1 {
					check(t, lock.Rollback(ctx))
				}
				var worked bool
				if producer {
					worked, err = poll(ctx)
				} else {
					var n int64
					n, err = (Dispatcher{BatchSize: 1}).SweepBatches(ctx, pg.Wrap(db))
					worked = n == 1
				}
				check(t, err)
				if worked != (i < len(ids)) {
					t.Fatalf("poll %d worked=%v", i, worked)
				}
			}
			rows, err := db.Query(ctx, `SELECT (payload->>'ID')::bigint FROM grail_jobs.pending ORDER BY id`)
			check(t, err)
			got, err := pgx.CollectRows(rows, pgx.RowTo[BatchID])
			check(t, err)
			// The oldest first attempt is locked for exactly one poll.
			if want := []BatchID{ids[2], ids[1], ids[3], ids[0]}; !slices.Equal(got, want) {
				t.Fatalf("completion order %v want %v", got, want)
			}
		})
	}
}

// The ordered limit must be able to stop after one row, even on a warm
// connection with no planner knowledge of the requested sweep size.
func TestCallbackRecoveryPlans(t *testing.T) {
	t.Parallel()
	ctx := t.Context()
	db := testdb.Postgres(t, Migrations())
	tx, err := db.Begin(ctx)
	check(t, err)
	defer testdb.Rollback(t, tx)
	_, err = tx.Exec(ctx, `
 INSERT INTO grail_jobs.batches(description,metadata,started_at,callback_attempt,on_finish)
 SELECT 'stalled','{}', now()-interval '1 day',
 CASE WHEN n%3=0 THEN now()-interval '5 minutes' END,
 CASE WHEN n%2=0 THEN '{"Queue":"finish","RequireProducer":true}'::jsonb END
 FROM generate_series(1,5000) n;
 ANALYZE grail_jobs.batches;
 SET LOCAL plan_cache_mode=force_generic_plan;
 PREPARE sweep(int,timestamptz) AS `+sweepPage)
	check(t, err)
	for _, query := range []string{producerPage, "EXECUTE sweep(1,NULL)", "EXECUTE sweep(1,now())"} {
		rows, err := tx.Query(ctx, "EXPLAIN (COSTS OFF) "+query)
		check(t, err)
		plan, err := pgx.CollectRows(rows, pgx.RowTo[string])
		check(t, err)
		text := strings.Join(plan, "\n")
		if !strings.Contains(text, "using batches_callback_order ") || strings.Contains(text, "Sort") {
			t.Errorf("callback poll lacks ordered index scan:\n%s", text)
		}
	}
}
