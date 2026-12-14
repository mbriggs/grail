package job

import (
	"context"
	"errors"
	"fmt"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
	"grail/internal/testcases"
	"grail/internal/testdb"
)

// Put the earliest admission last in the heap. While a worker owns that
// row, neither clear path should hold any later admission hostage. Once the
// worker resolves, every other original admission must be removed.
func TestClearContention(t *testing.T) {
	t.Parallel()
	runCase := testcases.Expect(t, 3*4)
	db := testdb.Postgres(t, Migrations())
	_, err := db.Exec(t.Context(), "CREATE INDEX reverse_heap ON grail_jobs.pending(admission_id DESC)")
	check(t, err)
	for _, size := range []int{0, 1, 2} {
		for _, outcome := range []string{"claim", "rollback", "retry", "retry-before-snapshot"} {
			runCase(fmt.Sprintf("size%d/%s", size, outcome), func(t *testing.T) {
				checkClearContention(t, db, size, outcome)
			})
		}
	}
}

func checkClearContention(t *testing.T, db *pgxpool.Pool, size int, outcome string) {
	ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
	defer cancel()
	q := Queue[int](t.Name())
	check(t, pgx.BeginFunc(ctx, db, func(tx pgx.Tx) error { return q.EnqueueAll(ctx, tx, []int{1, 2, 3, 4}) }))
	_, err := db.Exec(ctx, "CLUSTER grail_jobs.pending USING reverse_heap")
	check(t, err)
	worker, err := db.Begin(ctx)
	check(t, err)
	defer worker.Rollback(context.Background())
	job, err := takeTx(ctx, worker, string(q), 0)
	check(t, err)
	if string(job.payload) != "1" {
		t.Fatalf("unexpected claim %s", job.payload)
	}
	retry := resolution{action: reschedule, cause: errors.New("retry")}
	// Here the retry is already due at statement start, but uncommitted.
	// The timestamp alone cannot distinguish it from the original admission.
	if outcome == "retry-before-snapshot" {
		check(t, job.apply(ctx, worker, retry))
	}
	admin, err := db.Acquire(ctx)
	check(t, err)
	defer admin.Release()
	var deleted int64
	var clearErr error
	pid := int32(admin.Conn().PgConn().PID())
	done := make(chan struct{})
	go func() {
		defer close(done)
		clearErr = pgx.BeginFunc(ctx, admin, func(tx pgx.Tx) error {
			if _, err := tx.Exec(ctx, "SET LOCAL enable_indexscan=off; SET LOCAL enable_bitmapscan=off"); err != nil {
				return err
			}
			var err error
			if size == 0 {
				deleted, err = q.Admin().ClearReady(ctx, tx)
			} else {
				deleted, err = q.Admin().ClearReadyInBatches(ctx, tx, size)
			}
			return err
		})
	}()
	defer func() { cancel(); <-done }()
	for {
		var waiting bool
		check(t, worker.QueryRow(ctx, "SELECT pg_backend_pid()=ANY(pg_blocking_pids($1))", pid).Scan(&waiting))
		if waiting {
			break
		}
		select {
		case <-done:
			t.Fatalf("clear did not wait for claim: %v", clearErr)
		case <-time.After(time.Millisecond):
		}
	}
	var unlocked int
	check(t, worker.QueryRow(ctx, `SELECT count(*) FROM (SELECT id FROM grail_jobs.pending
 WHERE queue=$1 AND id<>$2 FOR UPDATE SKIP LOCKED) available`, string(q), job.id).Scan(&unlocked))
	if unlocked != 3 {
		t.Errorf("clear locked %d later jobs before the first admission", 3-unlocked)
	}
	if outcome == "rollback" {
		check(t, worker.Rollback(ctx))
	} else {
		if outcome == "retry" {
			check(t, job.apply(ctx, worker, retry))
		}
		check(t, worker.Commit(ctx))
	}
	<-done
	check(t, clearErr)
	var remaining []int
	check(t, db.QueryRow(ctx, "SELECT array_agg(payload::int ORDER BY id) FROM grail_jobs.pending WHERE queue=$1", string(q)).Scan(&remaining))
	if outcome == "rollback" {
		if deleted != 4 || len(remaining) != 0 {
			t.Fatal(deleted, remaining)
		}
	} else if deleted != 3 || len(remaining) != 1 || remaining[0] != 1 {
		t.Fatal(deleted, remaining)
	}
}
