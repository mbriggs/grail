package job

import (
	"context"
	"io/fs"
	"testing"
	"time"

	"github.com/mbriggs/grail/internal/testdb"
	"github.com/mbriggs/grail/migrate"
	migratepg "github.com/mbriggs/grail/migrate/pg"
	"github.com/mbriggs/grail/record"
	"github.com/mbriggs/grail/record/pg"
)

// The job that stands for a new one can't start before that transaction commits.
func TestDiscardIfWaitingHoldsJob(t *testing.T) {
	t.Parallel()
	ctx := t.Context()
	pool := testdb.Postgres(t, Migrations())
	db := pg.Wrap(pool)
	const q Queue[int] = "sync"
	wake := Options{Concurrency: Concurrency{Key: "one", OnConflict: DiscardIfWaiting}}
	check(t, q.SubmitWith(ctx, db, 1, wake))
	tx, err := pool.Begin(ctx)
	check(t, err)
	defer testdb.Rollback(t, tx)
	check(t, q.EnqueueWith(ctx, pg.WrapTx(tx), 2, wake))
	handler := q.Handle(func(context.Context, int64, int) error { return nil })
	if worked, pollErr := pollOne(ctx, pool, handler); worked || pollErr != nil {
		t.Fatal("a worker took the job", pollErr)
	}
	// A clear that began before the commit must not take the job with it.
	cleared := make(chan int64, 1)
	go func() {
		n, clearErr := q.ClearReadyInBatches(ctx, db, 10)
		if clearErr != nil {
			t.Error(clearErr)
		}
		cleared <- n
	}()
	for waits := false; !waits; {
		if len(cleared) > 0 {
			t.Fatal("the clear didn't wait for the job")
		}
		check(t, pool.QueryRow(ctx, "SELECT EXISTS(SELECT FROM pg_stat_activity WHERE wait_event_type='Lock' AND query LIKE '%DELETE FROM grail_jobs.pending%' AND datname=current_database())").Scan(&waits))
	}
	check(t, tx.Commit(ctx))
	if n := <-cleared; n != 0 {
		t.Fatalf("cleared %d", n)
	}
	if worked, pollErr := pollOne(ctx, pool, handler); !worked || pollErr != nil {
		t.Fatal("no job", pollErr)
	}
}

// A job that a worker is just taking may already have read the old state.
func TestDiscardIfWaitingSkipsClaim(t *testing.T) {
	t.Parallel()
	ctx := t.Context()
	pool := testdb.Postgres(t, Migrations())
	const q Queue[int] = "sync"
	wake := Options{Concurrency: Concurrency{Key: "one", OnConflict: DiscardIfWaiting}}
	check(t, q.SubmitWith(ctx, pg.Wrap(pool), 1, wake))
	tx, err := pool.Begin(ctx)
	check(t, err)
	defer testdb.Rollback(t, tx)
	var id int64
	check(t, tx.QueryRow(ctx, "SELECT job_id FROM grail_jobs.poll('sync','token','1 minute',10)").Scan(&id))
	soon, cancel := context.WithTimeout(ctx, 20*time.Second)
	defer cancel()
	check(t, q.SubmitWith(soon, pg.Wrap(pool), 2, wake))
	check(t, tx.Commit(ctx))
	if n := queued(t, pg.Wrap(pool)); n != 2 {
		t.Fatal(n)
	}
}

// A wait or a shutdown takes the attempt back, so any stored job may have run.
func TestConflictMigration(t *testing.T) {
	t.Parallel()
	ctx := t.Context()
	pool := testdb.Postgres(t, Migrations())
	db := pg.Wrap(pool)
	r := migrate.Runner{Connect: migratepg.Connect, URL: pool.Config().ConnString(), Environment: "test", Sources: []fs.FS{Migrations()}}
	check(t, r.Rollback(ctx, 3))
	const q Queue[int] = "sync"
	drop := Options{Concurrency: Concurrency{Key: "one", OnConflict: Discard}, At: time.Now().Add(time.Hour)}
	check(t, db.Transaction(ctx, func(tx record.Tx) error { return q.EnqueueAllWith(ctx, tx, []int{1, 2}, drop) }))
	check(t, r.Migrate(ctx))
	var kept int
	check(t, pool.QueryRow(ctx, "SELECT count(*) FROM grail_jobs.pending WHERE claimed_at IS NOT NULL AND NOT discard_on_conflict").Scan(&kept))
	if kept != 2 {
		t.Fatal(kept)
	}
}
