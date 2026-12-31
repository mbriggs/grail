package job

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/mbriggs/grail/internal/testcases"
	"github.com/mbriggs/grail/internal/testdb"
	jobadmin "github.com/mbriggs/grail/job/admin"
	"github.com/mbriggs/grail/record"
	"github.com/mbriggs/grail/record/pg"
)

func TestSavepointFailure(t *testing.T) {
	t.Parallel()
	run := testcases.Expect(t, 16)
	for _, stage := range []string{"handler", "stop", "external", "batch"} {
		for _, cmd := range []string{"rollback to", "release"} {
			for _, fault := range []string{"cancel", "lost"} {
				run(stage+"/"+cmd+"/"+fault, func(t *testing.T) { testSavepointFailure(t, stage, cmd, fault) })
			}
		}
	}
}

func testSavepointFailure(t *testing.T, stage, cmd, fault string) {
	// Every save fails here. One second shows as much as a minute.
	ctx, events := observeEvents(t, context.WithValue(t.Context(), limitsKey{}, limits{call: time.Minute, app: time.Minute, save: time.Second}))
	db := testdb.Postgres(t, Migrations())
	cfg := db.Config()
	f := &testdb.CommandFault{}
	cfg.ConnConfig.Tracer = f

	if fault == "lost" {
		cfg.MaxConns = 1
		f.Drop = testdb.DropNextReply(cfg.ConnConfig)

	}
	worker, err := pgxpool.NewWithConfig(ctx, cfg)
	check(t, err)
	defer worker.Close()
	const q Queue[int] = "work"
	rejected := errors.New("application failure")
	write := func(tx record.Tx) error {
		check(t, Queue[int]("effect").Enqueue(t.Context(), tx, 2))
		f.Prefix = cmd + " savepoint "
		if cmd == "rollback to" {
			return rejected
		}
		return nil
	}
	if stage == "batch" {
		id, startErr := StartBatch(ctx, pg.Wrap(db), BatchOptions{OnSuccess: BatchCallback{Queue: "success"}, OnFinish: BatchCallback{Queue: "finish", RequireProducer: true}}, nil)
		check(t, startErr)
		p := Producer[BatchResult]{Queue: "finish", AroundEnqueue: func(ctx context.Context, tx record.Tx, _ *Entry[BatchResult], next Next) error {
			if nextErr := next(ctx); nextErr != nil {
				return nextErr
			}
			// Finish the individual producer savepoint first. Fail the pair.
			f.SkipFirst = true
			return write(tx)
		}}
		_, err = mustBatchCallbacks(t, worker, ForCallbacks(p))(ctx)
		status, readErr := jobadmin.Batch(ctx, pg.Wrap(db), id)
		check(t, readErr)
		if !status.AwaitingProducer || status.FinishedAt != nil || status.CallbackError != "" {
			t.Errorf("batch advanced: %+v", status)
		}
	} else {
		check(t, q.Submit(ctx, pg.Wrap(db), 1))
		r := Runner[int]{Queue: q, Rules: []Rule[int]{{Discard: true, Match: func(error) bool { return true }}}}
		handlerErr := errors.New("stop this job")
		if stage != "handler" {
			r.OnStop = func(_ context.Context, tx record.Tx, _ *int, _ Stop) error { return write(tx) }
		}
		if stage == "external" {
			_, err = pollOne(ctx, worker, r.Handle(func(context.Context, int64, int) error { return handlerErr }))
		} else {
			_, err = pollOne(ctx, worker, r.HandleTx(func(_ context.Context, tx record.Tx, _ int64, _ int) error {
				if stage == "stop" {
					return handlerErr
				}
				return write(tx)
			}))
		}
		if stage != "handler" && !errors.Is(err, handlerErr) {
			t.Error("missing original failure", err)
		}
		var attempts int
		var leased bool
		check(t, db.QueryRow(ctx, "SELECT attempts,claim_token IS NOT NULL FROM grail_jobs.pending WHERE queue='work' AND failed_at IS NULL").Scan(&attempts, &leased))
		// The claim committed before the handler, so the attempt counts. Only a finished
		// external handler's job stays claimed, since its work can't be undone.
		if leased != (stage == "external") || attempts != 1 {
			t.Errorf("attempts=%d leased=%v", attempts, leased)
		}
		checkKinds(t, *events, Enqueue, Claim, Started, Interrupted)
	}
	var effects int
	check(t, db.QueryRow(ctx, "SELECT count(*) FROM grail_jobs.pending WHERE queue<>'work'").Scan(&effects))
	f.Check(t)
	if err == nil || fault == "cancel" && !errors.Is(err, context.Canceled) {
		t.Fatal("unexpected savepoint result", err)
	}
	if cmd == "rollback to" {
		// A lost savepoint reply can also make the outer rollback fail.
		// Each failure exposes its operation separately from the cleanup cause.
		if errors.Is(err, rejected) {
			t.Fatalf("operation escaped rollback failure: %v", err)
		}
		cause := err
		for !errors.Is(cause, rejected) {
			var failure *record.RollbackError
			if !errors.As(cause, &failure) || failure.RollbackErr == nil || failure.OpErr == nil {
				t.Fatalf("lost operation in %v", cause)
			}
			cause = failure.OpErr
		}
	}
	if effects != 0 {
		t.Fatalf("effects=%d err=%v", effects, err)
	}
}

// An interrupted acknowledgement can be durable. Run another poll from
// an independent connection to distinguish the two server outcomes.
func TestJobCommitReply(t *testing.T) {
	t.Parallel()
	for _, outcome := range []string{"accepted", "constraint"} {
		t.Run(outcome, func(t *testing.T) {
			// The only connection is gone after the fault, so don't try to release the job for long.
			ctx, events := observeEvents(t, context.WithValue(t.Context(), limitsKey{}, limits{call: time.Minute, app: time.Minute, save: time.Second}))
			db := testdb.Postgres(t, Migrations())
			_, err := db.Exec(ctx, "CREATE TABLE effects(id bigint UNIQUE DEFERRABLE INITIALLY DEFERRED)")
			check(t, err)
			const q Queue[int] = "commit"
			check(t, q.Submit(ctx, pg.Wrap(db), 1))
			cfg := db.Config().ConnConfig
			f := &testdb.CommandFault{Drop: testdb.DropNextReply(cfg)}
			cfg.Tracer = f
			conn, err := pgx.ConnectConfig(ctx, cfg)
			check(t, err)
			defer testcases.CloseContext(t, conn)
			var calls, commits, rollbacks int
			handle := func(ctx context.Context, tx record.Tx, id int64, _ int) error {
				calls++
				check(t, tx.AfterCommit(func() { commits++ }))
				check(t, tx.AfterRollback(func() { rollbacks++ }))
				_, execErr := tx.Exec(ctx, "INSERT INTO effects VALUES($1)", id)
				check(t, execErr)
				if calls == 1 {
					if outcome == "constraint" {
						_, execErr = tx.Exec(ctx, "INSERT INTO effects VALUES($1)", id)
						check(t, execErr)
					}
					f.Prefix = "commit"
				}
				return nil
			}
			_, err = pollOne(ctx, conn, q.HandleTx(handle))
			f.Check(t)
			if err == nil {
				t.Fatal("missing commit error")
			}
			checkKinds(t, *events, Enqueue, Claim, Started, Interrupted)
			// A violated constraint undoes the handler's work and commits a retry.
			wantRetries := 0
			if outcome == "constraint" {
				wantRetries = 1
			}
			if commits != 0 || rollbacks != wantRetries {
				t.Fatal("unconfirmed transaction ran callbacks")
			}
			assertRows := func(wantEffects, wantPending int) {
				t.Helper()
				var effects, pending int
				check(t, db.QueryRow(ctx, "SELECT (SELECT count(*) FROM effects), (SELECT count(*) FROM grail_jobs.pending)").Scan(&effects, &pending))
				if effects != wantEffects || pending != wantPending {
					t.Fatalf("effects=%d pending=%d, want %d and %d", effects, pending, wantEffects, wantPending)
				}
			}
			assertRows(1-wantRetries, wantRetries)
			_, err = db.Exec(ctx, "UPDATE grail_jobs.pending SET available_at=now()")
			check(t, err)
			worked, err := pollOne(t.Context(), db, q.HandleTx(handle))
			check(t, err)
			assertRows(1, 0)
			if worked != (wantRetries == 1) || calls != 1+wantRetries || commits != wantRetries || rollbacks != wantRetries {
				t.Fatalf("worked=%v calls=%d commits=%d rollbacks=%d", worked, calls, commits, rollbacks)
			}
		})
	}
}
