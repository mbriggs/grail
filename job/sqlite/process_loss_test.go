package sqlitejob

import (
	"context"
	"errors"
	"fmt"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/mbriggs/grail/internal/testdb"
	"github.com/mbriggs/grail/job"
)

type labelHandler = func(context.Context, int64, int) error

// Exercise both public adapters with the same supervisor and operator actions.
type printer struct {
	run                        func(context.Context, job.Process) error
	poll                       func(context.Context, labelHandler) (bool, error)
	processes                  func() ([]job.ProcessStatus, error)
	prune                      func() (int64, error)
	expireProcess, expireClaim func() error
	stats                      func() (job.Stats, error)
}

func newPrinter(t *testing.T, engine string) (context.Context, printer) {
	t.Helper()
	ctx, cancel := context.WithTimeout(t.Context(), 15*time.Second)
	t.Cleanup(cancel)
	s := job.Supervisor{}
	opts := job.Options{Concurrency: job.Concurrency{Key: "single", Limit: 1}}
	if engine == "SQLite" {
		db, other := openQueue(t)
		const q Queue[int] = "labels"
		for i := 1; i <= 3; i++ {
			mustOK(t, q.SubmitWith(ctx, db, i, opts))
		}
		mustOK(t, other.PingContext(ctx))
		return ctx, printer{
			run: func(ctx context.Context, p job.Process) error { return s.RunSQLite(ctx, db, p) },
			poll: func(ctx context.Context, h labelHandler) (bool, error) {
				poll, err := q.Handle(h).Poll(db)
				if err != nil {
					return false, err
				}
				return poll(ctx)
			},
			processes: func() ([]job.ProcessStatus, error) { return job.SQLiteProcesses(ctx, other) },
			prune:     func() (int64, error) { return job.PruneSQLiteProcesses(ctx, other, 1) },
			expireProcess: func() error {
				_, err := other.ExecContext(ctx, "UPDATE grail_jobs_processes SET expires_at=0")
				return err
			},
			expireClaim: func() error {
				_, err := other.ExecContext(ctx, "UPDATE grail_jobs_pending SET available_at=0 WHERE token IS NOT NULL")
				return err
			},
			stats: func() (job.Stats, error) { return q.Stats(ctx, other) },
		}
	}
	db := testdb.Postgres(t, job.Migrations())
	const q job.Queue[int] = "labels"
	mustOK(t, pgx.BeginFunc(ctx, db, func(tx pgx.Tx) error {
		for i := 1; i <= 3; i++ {
			if err := q.EnqueueWith(ctx, tx, i, opts); err != nil {
				return err
			}
		}
		return nil
	}))
	return ctx, printer{
		run:       func(ctx context.Context, p job.Process) error { return s.Run(ctx, db, p) },
		poll:      func(ctx context.Context, h labelHandler) (bool, error) { return q.PerformOne(ctx, db, h) },
		processes: func() ([]job.ProcessStatus, error) { return job.Processes(ctx, db) },
		prune:     func() (int64, error) { return job.PruneProcesses(ctx, db, 1) },
		expireProcess: func() error {
			_, err := db.Exec(ctx, "UPDATE grail_jobs.processes SET expires_at=now()-interval '1 second'")
			return err
		},
		expireClaim: func() error {
			_, err := db.Exec(ctx, "UPDATE grail_jobs.pending SET available_at=now() WHERE claim_token IS NOT NULL")
			return err
		},
		stats: func() (job.Stats, error) { return q.Admin().Stats(ctx, db) },
	}
}

func TestPruneDuringClaim(t *testing.T) {
	for _, engine := range []string{"PostgreSQL", "SQLite"} {
		for _, mode := range []string{"live", "transferred"} {
			t.Run(engine+"/"+mode, func(t *testing.T) {
				t.Parallel()
				ctx, p := newPrinter(t, engine)
				checkStats := func(want job.Stats) {
					t.Helper()
					got, err := p.stats()
					mustOK(t, err)
					got.Latency = 0
					if got != want {
						t.Fatalf("stats %+v, want %+v", got, want)
					}
				}
				// Let startup pruning finish before expiring the registration.
				started := make(chan struct{}, 1)
				parent, stop := context.WithCancel(job.WithObserver(ctx, func(_ context.Context, e job.Event) {
					if e.Kind == job.ProcessesPruned {
						select {
						case started <- struct{}{}:
						default:
						}
					}
				}))
				entered := make(chan int64, 1)
				release := make(chan struct{})
				done := make(chan error, 1)
				var result error
				poll := func(work context.Context) (bool, error) {
					defer stop()
					worked, err := p.poll(work, func(_ context.Context, id int64, v int) error {
						if v != 1 {
							return errors.New("wrong first label")
						}
						entered <- id
						select {
						case <-release:
							return nil
						case <-parent.Done():
							return parent.Err()
						}
					})
					result = err
					return worked, err
				}
				w := job.Worker{Queues: []job.Poll{poll}, OnError: func(error) {}}
				go func() { done <- p.run(parent, w.Process("printer")); close(done) }()
				defer func() {
					stop()
					if err, ok := <-done; ok && err != nil && !errors.Is(err, context.Canceled) {
						t.Errorf("printer shutdown: %v", err)
					}
				}()
				var id int64
				select {
				case id = <-entered:
				case err := <-done:
					t.Fatal("worker stopped", err)
				case <-ctx.Done():
					t.Fatal(ctx.Err())
				}
				select {
				case <-started:
				case <-ctx.Done():
					t.Fatal(ctx.Err())
				}
				checkStats(job.Stats{Claimed: 1, Blocked: 2})
				mustOK(t, p.expireProcess())
				rows, err := p.processes()
				if err != nil || len(rows) != 1 || !rows[0].Expired || rows[0].Name != "printer" {
					t.Fatal(rows, err)
				}
				if n, err := p.prune(); err != nil || n != 1 {
					t.Fatal(n, err)
				}
				if rows, err := p.processes(); err != nil || len(rows) != 0 {
					t.Fatal(rows, err)
				}
				checkStats(job.Stats{Claimed: 1, Blocked: 2})
				if worked, err := p.poll(ctx, func(context.Context, int64, int) error { return errors.New("early admission") }); worked || err != nil {
					t.Fatal(worked, err)
				}
				consume := func(want int) {
					t.Helper()
					worked, err := p.poll(ctx, func(_ context.Context, key int64, v int) error {
						if v != want || (key == id) != (want == 1) {
							return fmt.Errorf("job %d label %d, want label %d (original job %d)", key, v, want, id)
						}
						return nil
					})
					if !worked || err != nil {
						t.Fatal(worked, err)
					}
				}
				next := 2
				if mode == "transferred" {
					mustOK(t, p.expireClaim())
					checkStats(job.Stats{Expired: 1, Blocked: 2})
					// The first waiter takes the slot. On its completion the
					// displaced owner competes by its original ID.
					consume(2)
					next = 1
					checkStats(job.Stats{Ready: 1, Blocked: 1})
				}
				close(release)
				select {
				case err := <-done:
					mustOK(t, err)
				case <-ctx.Done():
					t.Fatal(ctx.Err())
				}
				if mode == "transferred" && !errors.Is(result, job.ErrClaimLost) || mode == "live" && result != nil {
					t.Fatal("late acknowledgement", result)
				}
				checkStats(job.Stats{Ready: 1, Blocked: 1})
				consume(next)
				checkStats(job.Stats{Ready: 1})
				consume(3)
				checkStats(job.Stats{})
			})
		}
	}
}
