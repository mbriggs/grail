package job

import (
	"context"
	"errors"
	"strings"
	"testing"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
	"grail/internal/testcases"
	"grail/internal/testdb"
)

// Cancel one savepoint command before transmission. PostgreSQL still
// accepts the next statement, including a COMMIT of the failed work.
type savepointFault struct {
	command string
	skip    bool
}

func (f *savepointFault) TraceQueryStart(ctx context.Context, _ *pgx.Conn, q pgx.TraceQueryStartData) context.Context {
	if f.command != "" && strings.HasPrefix(strings.ToLower(q.SQL), f.command+" savepoint ") {
		if f.skip {
			f.skip = false
			return ctx
		}
		f.command = ""
		ctx, cancel := context.WithCancel(ctx)
		cancel()
		return ctx
	}
	return ctx
}
func (*savepointFault) TraceQueryEnd(context.Context, *pgx.Conn, pgx.TraceQueryEndData) {}

func TestSavepointFailure(t *testing.T) {
	t.Parallel()
	run := testcases.Expect(t, 8)
	for _, stage := range []string{"handler", "stop", "external", "batch"} {
		for _, cmd := range []string{"rollback to", "release"} {
			run(stage+"/"+cmd, func(t *testing.T) {
				ctx, events := captureEvents(t)
				db := testdb.Postgres(t, Migrations())
				cfg := db.Config()
				f := &savepointFault{}
				cfg.ConnConfig.Tracer = f
				worker, err := pgxpool.NewWithConfig(ctx, cfg)
				check(t, err)
				defer worker.Close()
				const q Queue[int] = "work"
				rejected := errors.New("application failure")
				write := func(tx pgx.Tx) error {
					check(t, Queue[int]("effect").Enqueue(t.Context(), tx, 2))
					f.command = cmd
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
				if f.command != "" || effects != 0 || !errors.Is(err, context.Canceled) || cmd == "rollback to" && !errors.Is(err, rejected) {
					t.Fatalf("unreached=%q effects=%d err=%v", f.command, effects, err)
				}
			})
		}
	}
}
