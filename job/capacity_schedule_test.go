package job_test

import (
	"context"
	"encoding/json/v2"
	"errors"
	"fmt"
	"math/rand/v2"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/mbriggs/grail/internal/sim"
	"github.com/mbriggs/grail/internal/testcases"
	"github.com/mbriggs/grail/job"
	jobadmin "github.com/mbriggs/grail/job/admin"
	queues "github.com/mbriggs/grail/job/sqlite"
	"github.com/mbriggs/grail/record/sqlite"
	"github.com/mbriggs/grail/testdb"
	_ "modernc.org/sqlite"
)

type capacityStore struct {
	enqueue func(context.Context, int, job.Options) error
	run     func(context.Context, func(context.Context, int64, int) error) (bool, error)
	retry   func(context.Context) (bool, error)
	stats   func(context.Context) (jobadmin.Stats, error)
	reset   func(context.Context) error
}

func sqliteCapacity(t *testing.T) capacityStore {
	db := testdb.SQLite(t, queues.Migrations())
	db.SetMaxOpenConns(4)
	const queue queues.Queue[int] = "shared"
	runner := queues.Runner[int]{Queue: queue, Attempts: 1}
	return capacityStore{
		enqueue: func(ctx context.Context, n int, opts job.Options) error {
			return queue.SubmitWith(ctx, sqlite.Wrap(db), n, opts)
		},
		run: func(ctx context.Context, handle func(context.Context, int64, int) error) (bool, error) {
			registered, registerErr := runner.Handle(handle).Poll(db)
			if registerErr != nil {
				return false, registerErr
			}
			return registered(ctx)
		},
		retry: func(ctx context.Context) (bool, error) {
			failures, err := queue.Failures(ctx, db, 0, 1)
			if err != nil || len(failures) == 0 {
				return false, err
			}
			return queue.Retry(ctx, db, failures[0].FailureID)
		},
		stats: func(ctx context.Context) (jobadmin.Stats, error) { return queue.Stats(ctx, db) },
		reset: func(ctx context.Context) error {
			_, err := db.ExecContext(ctx, "DELETE FROM grail_jobs_pending")
			return err
		},
	}
}

// Digits enqueue with a new capacity. P completes a job, F parks it and
// R retries one parked job. A decrease never revokes existing reservations.
func (q capacityStore) replay(ctx context.Context, ops []byte) error {
	if err := q.reset(ctx); err != nil {
		return err
	}
	var unfailed, active, failed, limit int64
	pending := map[int]bool{}
	stop := errors.New("park this job")
	for i, op := range ops {
		switch op {
		case 'P', 'F':
			var value int
			ran, err := q.run(ctx, func(_ context.Context, _ int64, n int) error {
				value = n
				if op == 'F' {
					return stop
				}
				return nil
			})
			var wantErr error
			if ran && op == 'F' {
				wantErr = stop
			}
			if ran != (active > 0) || ran && !pending[value] || !errors.Is(err, wantErr) {
				return errors.Join(fmt.Errorf("perform: %q ran=%t value=%d", ops[:i+1], ran, value), err)
			}
			if ran {
				active--
				unfailed--
				if op == 'F' {
					failed++
				} else {
					delete(pending, value)
				}
			}
		case 'R':
			ok, err := q.retry(ctx)
			if err != nil || ok != (failed > 0) {
				return errors.Join(fmt.Errorf("retry: %q ok=%t", ops[:i+1], ok), err)
			}
			if ok {
				failed--
				unfailed++
			}
		default:
			limit = int64(op - '0')
			opts := job.Options{Concurrency: job.Concurrency{Key: "printer", Limit: int32(op - '0')}}
			if err := q.enqueue(ctx, i+1, opts); err != nil {
				return fmt.Errorf("enqueue: %q: %w", ops[:i+1], err)
			}
			unfailed++
			pending[i+1] = true
		}
		active = max(active, min(unfailed, limit))
		want := jobadmin.Stats{Ready: active, Blocked: unfailed - active, Failed: failed}
		got, err := q.stats(ctx)
		got.Latency = 0
		if err != nil || got != want || int64(len(pending)) != unfailed+failed {
			return errors.Join(fmt.Errorf("counts: %q got %+v want %+v", ops[:i+1], got, want), err)
		}
	}
	return nil
}

// Record what the adapter actually returned, independent of replay's
// reference counters. TLC checks the bounded schedules against Admission.
func (q capacityStore) trace(t *testing.T, ops string) {
	t.Helper()
	var result struct {
		Ops    string
		Counts [][3]int64
	}
	result.Ops = ops
	stats := q.stats
	q.stats = func(ctx context.Context) (jobadmin.Stats, error) {
		got, err := stats(ctx)
		result.Counts = append(result.Counts, [3]int64{got.Ready, got.Blocked, got.Failed})
		return got, err
	}
	if err := q.replay(t.Context(), []byte(ops)); err != nil {
		t.Fatal(err)
	}
	data, err := json.Marshal(result)
	if err != nil {
		t.Fatal(err)
	}
	t.Attr("grail.admission", string(data))
}

func TestCapacitySchedule(t *testing.T) {
	seeds, err := sim.Seeds()
	if err != nil {
		t.Fatal(err)
	}
	run := func(t *testing.T, store capacityStore) {
		for _, prefix := range []string{"111", "112", "121", "122", "211", "212", "221", "222"} {
			store.trace(t, prefix+"PPP")
			store.trace(t, prefix+"FRPPP")
		}
		store.trace(t, "1F2RPP")
		store.trace(t, "221FPRPP")
		for _, trace := range []string{"3332P", "1113"} {
			if err := store.replay(t.Context(), []byte(trace)); err != nil {
				t.Error(err)
			}
		}
		for _, seed := range seeds {
			ops := sim.ModelSchedule(seed, 50, func(r *rand.Rand) byte { return "123PPFR"[r.IntN(7)] })
			if replayErr := store.replay(t.Context(), ops); replayErr != nil {
				kind, _, _ := strings.Cut(replayErr.Error(), ":")
				short := sim.Shrink(ops, func(candidate []byte) bool {
					err := store.replay(t.Context(), candidate)
					return err != nil && strings.HasPrefix(err.Error(), kind+":")
				})
				t.Fatalf("GRAIL_SIM_SEED=%d minimal=%q: %v", seed, short, replayErr)
			}
		}
	}
	testcases.RunEngines(t, func(t *testing.T) { run(t, postgresCapacity(t)) }, func(t *testing.T) { run(t, sqliteCapacity(t)) })
}

func TestCapacityActors(t *testing.T) {
	run := func(t *testing.T, q capacityStore) {
		ctx, cancel := context.WithTimeout(t.Context(), 15*time.Second)
		defer cancel()
		var seen [6]atomic.Int32
		var active atomic.Int32
		started, expanded, full, release := make(chan struct{}), make(chan struct{}), make(chan struct{}), make(chan struct{})
		wait := func(signal <-chan struct{}) error {
			select {
			case <-signal:
				return nil
			case <-ctx.Done():
				return ctx.Err()
			}
		}
		enqueue := func(n int, limit int32) error {
			return q.enqueue(ctx, n, job.Options{Concurrency: job.Concurrency{Key: "shared", Limit: limit}})
		}
		if err := enqueue(0, 1); err != nil {
			t.Fatal(err)
		}
		perform := func(ctx context.Context, _ int64, n int) error {
			if n < 0 || n >= len(seen) || seen[n].Add(1) != 1 {
				return fmt.Errorf("duplicate or invalid delivery %d", n)
			}
			current := active.Add(1)
			defer active.Add(-1)
			if current > 2 {
				return fmt.Errorf("active handlers %d exceed capacity 2", current)
			}
			switch n {
			case 0:
				close(started)
				return wait(release)
			case 1:
				close(full)
				return wait(release)
			}
			return nil
		}
		// Hold the first two handlers across expansion and a competing poll.
		// The remaining jobs must stay blocked until a handler returns.
		actors := sim.Actors{Do: func(ctx context.Context, s sim.Step) error {
			if s.Round == 0 {
				switch s.Actor {
				case 0:
					defer close(release)
					if err := wait(started); err != nil {
						return err
					}
					if err := enqueue(1, 2); err != nil {
						return err
					}
					close(expanded)
					for n := 2; n < len(seen); n++ {
						if err := enqueue(n, 2); err != nil {
							return err
						}
					}
					if err := wait(full); err != nil {
						return err
					}
					ran, err := q.run(ctx, perform)
					if ran {
						return errors.Join(errors.New("claimed above capacity"), err)
					}
					return err
				case 2:
					if err := wait(expanded); err != nil {
						return err
					}
				}
			}
			_, err := q.run(ctx, perform)
			return err
		}}
		if err := actors.Replay(ctx, 3, 5); err != nil {
			t.Fatal(err)
		}
		for i := range seen {
			if seen[i].Load() != 1 {
				t.Fatal("missing delivery", i)
			}
		}
		if stats, err := q.stats(t.Context()); err != nil || stats != (jobadmin.Stats{}) {
			t.Fatal(stats, err)
		}
	}
	testcases.RunEngines(t, func(t *testing.T) { run(t, postgresCapacity(t)) }, func(t *testing.T) { run(t, sqliteCapacity(t)) })
}
