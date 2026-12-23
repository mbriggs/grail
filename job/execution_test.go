package job

import (
	"context"
	"database/sql"
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/mbriggs/grail/internal/jobrun"
	"github.com/mbriggs/grail/internal/testdb"
	"github.com/mbriggs/grail/record"
	"github.com/mbriggs/grail/record/pg"
)

func TestMissingHandlerDoesNotClaim(t *testing.T) {
	t.Parallel()
	ctx, db := t.Context(), testdb.Postgres(t, Migrations())
	for _, q := range []Queue[int]{"external", "transactional"} {
		check(t, q.Submit(ctx, pg.Wrap(db), 1))
		var worked bool
		var err error
		if q == "external" {
			worked, err = pollOne(ctx, db, q.Handle(nil))
		} else {
			worked, err = pollOne(ctx, db, q.HandleTx(nil))
		}
		if worked || err == nil {
			t.Errorf("%s: worked=%v err=%v", q, worked, err)
		}
		var attempts int
		check(t, db.QueryRow(ctx, "SELECT attempts FROM grail_jobs.pending WHERE queue=$1", string(q)).Scan(&attempts))
		if attempts != 0 {
			t.Errorf("%s: consumed %d attempts", q, attempts)
		}
	}
}

func TestLeasedExecution(t *testing.T) {
	t.Parallel()
	db := testdb.Postgres(t, Migrations())
	cfg := db.Config()
	cfg.MaxConns = 1
	cfg.MinConns = 0
	ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
	defer cancel()
	worker, err := pgxpool.NewWithConfig(ctx, cfg)
	check(t, err)
	defer worker.Close()
	q := Queue[string]("leases")
	check(t, pgx.BeginFunc(ctx, db, func(tx pgx.Tx) error { return q.Enqueue(ctx, pg.WrapTx(tx), "ok") }))
	worked, err := pollOne(ctx, worker, q.Handle(func(ctx context.Context, id int64, v string) error {
		if v != "ok" || id == 0 {
			t.Fatal(v, id)
		}
		// The worker must release its only connection and commit the claim.
		if pingErr := worker.Ping(ctx); pingErr != nil {
			return pingErr
		}
		if _, takeErr := take(ctx, pg.Wrap(db), string(q), 0); !errors.Is(takeErr, sql.ErrNoRows) {
			t.Fatalf("claim already held: %v", takeErr)
		}
		return nil
	}))
	check(t, err)
	if !worked {
		t.Fatal("no work")
	}
	if _, err := take(ctx, pg.Wrap(db), string(q), 0); !errors.Is(err, sql.ErrNoRows) {
		t.Fatal("acknowledged job visible", err)
	}
}

func TestExpiredClaim(t *testing.T) {
	t.Parallel()
	db := testdb.Postgres(t, Migrations())
	ctx := t.Context()
	q := Queue[string]("crash")
	check(t, pgx.BeginFunc(ctx, db, func(tx pgx.Tx) error { return q.Enqueue(ctx, pg.WrapTx(tx), "recover") }))
	first, err := take(ctx, pg.Wrap(db), string(q), 0)
	check(t, err)
	expire := func() {
		_, execErr := db.Exec(ctx, "UPDATE grail_jobs.pending SET available_at=now()")
		check(t, execErr)
	}
	check(t, first.renew(ctx, pg.Wrap(db)))
	if _, takeErr := take(ctx, pg.Wrap(db), string(q), 0); !errors.Is(takeErr, sql.ErrNoRows) {
		t.Fatal("renewal failed", takeErr)
	}
	expire()
	if renewErr := first.renew(ctx, pg.Wrap(db)); !errors.Is(renewErr, ErrClaimLost) {
		t.Fatal("revived expired lease", renewErr)
	}
	next, err := take(ctx, pg.Wrap(db), string(q), 0)
	check(t, err)
	if first.id != next.id || next.attempt != 2 || first.token == next.token {
		t.Fatal(first, next)
	}
	for _, err := range []error{first.apply(ctx, pg.Wrap(db), resolution{}), first.apply(ctx, pg.Wrap(db), resolution{action: park, cause: errors.New("late")}), first.renew(ctx, pg.Wrap(db))} {
		if !errors.Is(err, ErrClaimLost) {
			t.Fatal("stale worker", err)
		}
	}
	check(t, next.apply(ctx, pg.Wrap(db), resolution{}))
}

func TestFailures(t *testing.T) {
	t.Parallel()
	db := testdb.Postgres(t, Migrations())
	ctx := t.Context()
	q := Queue[string]("errors")
	check(t, pgx.BeginFunc(ctx, db, func(tx pgx.Tx) error { return q.Enqueue(ctx, pg.WrapTx(tx), "bad") }))
	var id int64
	for i := 1; i <= jobrun.DefaultAttempts; i++ {
		worked, err := pollOne(ctx, db, q.HandleTx(func(ctx context.Context, tx record.Tx, key int64, v string) error {
			id = key
			_, err := tx.Exec(ctx, "INSERT INTO grail_jobs.deliveries(job_id,recipient,subject,body) VALUES($1,'x','x','x')", id)
			check(t, err)
			panic("boom")
		}))
		if !worked || err == nil || !strings.Contains(err.Error(), "boom") {
			t.Fatal(worked, err)
		}
		var attempts int
		var failed, delayed bool
		var msg string
		check(t, db.QueryRow(ctx, "SELECT attempts,failed_at IS NOT NULL,available_at>now(),last_error FROM grail_jobs.pending WHERE id=$1", id).Scan(&attempts, &failed, &delayed, &msg))
		if attempts != i || failed != (i == jobrun.DefaultAttempts) || !delayed || !strings.Contains(msg, "boom") {
			t.Fatal(attempts, failed, delayed, msg)
		}
		_, err = db.Exec(ctx, "UPDATE grail_jobs.pending SET available_at=now()")
		check(t, err)
	}
	if _, err := take(ctx, pg.Wrap(db), string(q), 0); !errors.Is(err, sql.ErrNoRows) {
		t.Fatal(err)
	}
	failures, err := q.Failures(ctx, pg.Wrap(db), 0, 1)
	check(t, err)
	if len(failures) != 1 || failures[0].JobID != id {
		t.Fatal(failures)
	}
	for _, want := range []int64{1, 0} {
		n, retryErr := q.Retry(ctx, pg.Wrap(db), failures[0].ID)
		if retryErr != nil || n != want {
			t.Fatal(n, retryErr)
		}
	}
	worked, err := pollOne(ctx, db, q.Handle(func(_ context.Context, key int64, v string) error {
		if key != id || v != "bad" {
			t.Fatal(key, v)
		}
		return nil
	}))
	check(t, err)
	if !worked {
		t.Fatal("retry lost")
	}
	_, err = db.Exec(ctx, `INSERT INTO grail_jobs.pending(queue,payload) VALUES('errors','{}')`)
	check(t, err)
	worked, err = pollOne(ctx, db, q.Handle(func(context.Context, int64, string) error { t.Fatal("invalid payload dispatched"); return nil }))
	if !worked || !errors.Is(err, ErrInvalidPayload) {
		t.Fatal(worked, err)
	}
	var failed int
	check(t, db.QueryRow(ctx, "SELECT count(*) FROM grail_jobs.pending WHERE failed_at IS NOT NULL AND attempts=1").Scan(&failed))
	if failed != 1 {
		t.Fatal(failed)
	}
}
