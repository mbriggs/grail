package job

import (
	"context"
	"errors"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
	"grail/internal/testcases"
	"grail/internal/testdb"
	"grail/record"
)

// Either cancel before transmission, leaving PostgreSQL ready to commit
// the failed work, or consume the reply and lose the connection.
type commandFault struct {
	command string
	skip    bool
	drop    *atomic.Bool
	conn    *pgx.Conn
}

func (f *commandFault) TraceQueryStart(ctx context.Context, conn *pgx.Conn, q pgx.TraceQueryStartData) context.Context {
	if f.command != "" && strings.HasPrefix(strings.ToLower(q.SQL), f.command) {
		if f.skip {
			f.skip = false
			return ctx
		}
		f.command = ""
		f.conn = conn
		if f.drop != nil {
			f.drop.Store(true)
			return ctx
		}
		ctx, cancel := context.WithCancel(ctx)
		cancel()
		return ctx
	}
	return ctx
}

func (*commandFault) TraceQueryEnd(context.Context, *pgx.Conn, pgx.TraceQueryEndData) {}

func (f *commandFault) check(t *testing.T, err error) {
	t.Helper()
	if f.conn == nil || err == nil {
		t.Fatalf("command=%q err=%v", f.command, err)
	}
	if f.drop == nil {
		if !errors.Is(err, context.Canceled) {
			t.Fatal(err)
		}
	} else if f.drop.Load() || !f.conn.IsClosed() {
		t.Fatalf("reply pending=%v closed=%v err=%v", f.drop.Load(), f.conn.IsClosed(), err)
	}
}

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
	ctx, events := captureEvents(t)
	db := testdb.Postgres(t, Migrations())
	cfg := db.Config()
	f := &commandFault{}
	cfg.ConnConfig.Tracer = f

	if fault == "lost" {
		cfg.MaxConns = 1
		f.drop = testdb.DropNextReply(cfg.ConnConfig)

	}
	worker, err := pgxpool.NewWithConfig(ctx, cfg)
	check(t, err)
	defer worker.Close()
	const q Queue[int] = "work"
	rejected := errors.New("application failure")
	write := func(tx pgx.Tx) error {
		check(t, Queue[int]("effect").Enqueue(t.Context(), tx, 2))
		f.command = cmd + " savepoint "
		if cmd == "rollback to" {
			return rejected
		}
		return nil
	}
	if stage == "batch" {
		id, startErr := StartBatch(ctx, db, BatchOptions{OnSuccess: BatchCallback{Queue: "success"}, OnFinish: BatchCallback{Queue: "finish", RequireProducer: true}}, nil)
		check(t, startErr)
		p := Producer[BatchResult]{Queue: "finish", AroundEnqueue: func(ctx context.Context, tx pgx.Tx, _ *Entry[BatchResult], next Next) error {
			if err := next(ctx); err != nil {
				return err
			}
			// Finish the individual producer savepoint first. Fail the pair.
			f.skip = true
			return write(tx)
		}}
		_, err = BatchCallbacks(worker, ForCallbacks(p))(ctx)
		status, readErr := id.Status(ctx, db)
		check(t, readErr)
		if !status.AwaitingProducer || status.FinishedAt != nil || status.CallbackError != "" {
			t.Errorf("batch advanced: %+v", status)
		}
	} else {
		check(t, (Producer[int]{Queue: q}).Enqueue(ctx, db, 1))
		r := Runner[int]{Queue: q, Rules: []Rule[int]{{Discard: true, Match: func(error) bool { return true }}}}
		handlerErr := errors.New("stop this job")
		if stage != "handler" {
			r.OnStop = func(_ context.Context, tx pgx.Tx, _ Stop) error { return write(tx) }
		}
		if stage == "external" {
			_, err = r.PerformOne(ctx, worker, func(context.Context, int64, int) error { return handlerErr })
		} else {
			_, err = r.WorkOneTx(ctx, worker, func(_ context.Context, tx pgx.Tx, _ int64, _ int) error {
				if stage == "stop" {
					return handlerErr
				}
				return write(tx)
			})
		}
		if stage != "handler" && !errors.Is(err, handlerErr) {
			t.Error("missing original failure", err)
		}
		var attempts int
		var leased bool
		check(t, db.QueryRow(ctx, "SELECT attempts,claim_token IS NOT NULL FROM grail_jobs.pending WHERE queue='work' AND failed_at IS NULL").Scan(&attempts, &leased))
		// An external handler's claim committed before the callback.
		wantAttempts := 0
		if stage == "external" {
			wantAttempts = 1
		}
		if leased != (stage == "external") || attempts != wantAttempts {
			t.Errorf("attempts=%d leased=%v", attempts, leased)
		}
		checkKinds(t, *events, Enqueue, Claim, Started, Interrupted)
	}
	var effects int
	check(t, db.QueryRow(ctx, "SELECT count(*) FROM grail_jobs.pending WHERE queue<>'work'").Scan(&effects))
	f.check(t, err)
	if effects != 0 || cmd == "rollback to" && !errors.Is(err, rejected) {
		t.Fatalf("effects=%d err=%v", effects, err)
	}
}

// An interrupted acknowledgement can be durable. Run another poll from
// an independent connection to distinguish the two server outcomes.
func TestJobCommitReply(t *testing.T) {
	t.Parallel()
	for _, outcome := range []string{"accepted", "constraint"} {
		t.Run(outcome, func(t *testing.T) {
			ctx, events := captureEvents(t)
			db := testdb.Postgres(t, Migrations())
			_, err := db.Exec(ctx, "CREATE TABLE effects(id bigint UNIQUE DEFERRABLE INITIALLY DEFERRED)")
			check(t, err)
			const q Queue[int] = "commit"
			check(t, (Producer[int]{Queue: q}).Enqueue(ctx, db, 1))
			cfg := db.Config().ConnConfig
			f := &commandFault{drop: testdb.DropNextReply(cfg)}
			cfg.Tracer = f
			conn, err := pgx.ConnectConfig(ctx, cfg)
			check(t, err)
			defer conn.Close(ctx)
			var calls, commits, rollbacks int
			handle := func(ctx context.Context, tx pgx.Tx, id int64, _ int) error {
				calls++
				check(t, record.AfterCommit(tx, func() { commits++ }))
				check(t, record.AfterRollback(tx, func() { rollbacks++ }))
				_, err := tx.Exec(ctx, "INSERT INTO effects VALUES($1)", id)
				check(t, err)
				if calls == 1 {
					if outcome == "constraint" {
						_, err = tx.Exec(ctx, "INSERT INTO effects VALUES($1)", id)
						check(t, err)
					}
					f.command = "commit"
				}
				return nil
			}
			_, err = q.WorkOneTx(ctx, conn, handle)
			f.check(t, err)
			checkKinds(t, *events, Enqueue, Claim, Started, Interrupted)
			if commits != 0 || rollbacks != 0 {
				t.Fatal("unconfirmed transaction ran callbacks")
			}
			wantRetries := 0
			if outcome == "constraint" {
				wantRetries = 1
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
			worked, err := q.WorkOneTx(t.Context(), db, handle)
			check(t, err)
			assertRows(1, 0)
			if worked != (wantRetries == 1) || calls != 1+wantRetries || commits != wantRetries || rollbacks != 0 {
				t.Fatalf("worked=%v calls=%d commits=%d rollbacks=%d", worked, calls, commits, rollbacks)
			}
		})
	}
}
