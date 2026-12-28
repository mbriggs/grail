package job

import (
	"context"
	"errors"
	"log/slog"
	"slices"
	"testing"
	"time"

	"github.com/mbriggs/grail/record"
)

type waiting struct {
	attempts, counts int
	failed           bool
	seconds          float64
	last             string
}

func waitingJob(t *testing.T, db record.DB) (w waiting) {
	t.Helper()
	query := `SELECT attempts,(SELECT count(*) FROM jsonb_object_keys(retry_counts)),failed_at IS NOT NULL,
 CASE WHEN isfinite(available_at) THEN extract(epoch FROM available_at-clock_timestamp())::float8 ELSE 0 END,coalesce(last_error,'') FROM grail_jobs.pending ORDER BY id LIMIT 1`
	if isSQLite(db) {
		query = `SELECT attempts,(SELECT count(*) FROM json_each(coalesce(retry_counts,'{}'))),failed_at IS NOT NULL,
 (available_at-` + sqliteNow + `)/1000.0,coalesce(last_error,'') FROM grail_jobs_pending ORDER BY id LIMIT 1`
	}
	check(t, record.ScanRow(t.Context(), db, query, nil, &w.attempts, &w.counts, &w.failed, &w.seconds, &w.last))
	return w
}

// A job may wait more often than it may fail, and its failures still count.
func TestWaitUntilUsesNoAttempt(t *testing.T) {
	t.Parallel()
	bothEngines(t, func(t *testing.T, db record.DB) {
		const q Queue[int] = "orders"
		var kinds []EventKind
		ctx := WithObserver(t.Context(), func(_ context.Context, e Event) { kinds = append(kinds, e.Kind) })
		check(t, q.Submit(ctx, db, 1))
		busy := errors.New("come back later")
		next := WaitUntil(time.Now().Add(time.Hour), busy)
		runner := Runner[int]{Queue: q, Attempts: 2, Rules: []Rule[int]{{Name: "all", Match: func(err error) bool { return errors.Is(err, busy) }, Attempts: 1}},
			OnStop: func(context.Context, record.Tx, *int, Stop) error { t.Error("stopped"); return nil }}
		handler := runner.Handle(func(context.Context, int64, int) error { return next })
		for range 4 {
			if worked, err := pollHandler(t, ctx, db, handler); !worked || err != nil {
				t.Fatal(worked, err)
			}
			w := waitingJob(t, db)
			if w.attempts != 0 || w.counts != 0 || w.failed || w.seconds < 3590 || w.seconds > 3601 || w.last != next.Error() {
				t.Fatalf("%+v", w)
			}
			dueNow(t, db)
		}
		if n := len(kinds); kinds[n-1] != Deferred || slices.Contains(kinds, RetryScheduled) {
			t.Fatal(kinds)
		}
		next = errors.New("broken")
		if _, err := pollHandler(t, ctx, db, handler); err == nil {
			t.Fatal("no failure")
		}
		if w := waitingJob(t, db); w.attempts != 1 || w.failed {
			t.Fatalf("%+v", w)
		}
		next = WaitUntil(time.Time{}, nil)
		dueNow(t, db)
		if _, err := pollHandler(t, ctx, db, handler); err != nil {
			t.Fatal(err)
		}
		if w := waitingJob(t, db); w.attempts != 1 || w.seconds < 0.5 {
			t.Fatalf("a time in the past made a tight loop: %+v", w)
		}
		next = nil
		dueNow(t, db)
		if worked, err := pollHandler(t, ctx, db, handler); !worked || err != nil {
			t.Fatal(worked, err)
		}
	})
}

func TestWaitUntilKeepsSteps(t *testing.T) {
	t.Parallel()
	bothEngines(t, func(t *testing.T, db record.DB) {
		ctx := t.Context()
		const q Queue[int] = "orders"
		check(t, q.Submit(ctx, db, 1))
		var ran []string
		waits, broken := 0, true
		handler := Runner[int]{Queue: q, Attempts: 3, Resume: &ResumePolicy[int]{Wait: func(int, error) time.Duration { return 0 }}}.Handle(func(ctx context.Context, _ int64, _ int) error {
			if err := (Step{Name: "read"}).Run(ctx, func() error { ran = append(ran, "read"); return nil }); err != nil {
				return err
			}
			if broken { // Uses a resumption, which waiting must not forget.
				broken = false
				return errors.New("broken")
			}
			if err := (Step{Name: "check"}).Run(ctx, func() error { ran = append(ran, "check"); return nil }); err != nil {
				return err
			}
			return (Step{Name: "send"}).Run(ctx, func() error {
				if waits++; waits < 3 {
					return WaitUntil(time.Now(), errors.New("busy"))
				}
				ran = append(ran, "send")
				return nil
			})
		})
		_, err := pollHandler(t, ctx, db, handler)
		check(t, err)
		before := waitingJob(t, db)
		for range 3 {
			dueNow(t, db)
			_, err := pollHandler(t, ctx, db, handler)
			check(t, err)
			if waits < 3 {
				if w := waitingJob(t, db); w.attempts != before.attempts || w.counts != before.counts || w.counts != 1 {
					t.Fatalf("%+v, before %+v", w, before)
				}
			}
		}
		if !slices.Equal(ran, []string{"read", "check", "send"}) {
			t.Fatal(ran)
		}
	})
}

// The next job with the key runs while this one waits, and the batch waits for both.
func TestWaitUntilFreesItsPlace(t *testing.T) {
	t.Parallel()
	bothEngines(t, func(t *testing.T, db record.DB) {
		ctx := t.Context()
		const q Queue[int] = "orders"
		id, err := StartBatch(ctx, db, BatchOptions{}, func(tx record.Tx, id BatchID) error {
			keyed := Options{Batch: id, Concurrency: Concurrency{Key: "shop", Limit: 1, Duration: time.Hour}}
			return errors.Join(q.EnqueueWith(ctx, tx, 1, keyed), q.EnqueueWith(ctx, tx, 2, keyed))
		})
		check(t, err)
		var ran []int
		poll := func() {
			t.Helper()
			worked, pollErr := pollHandler(t, ctx, db, q.HandleTx(func(_ context.Context, _ record.Tx, _ int64, n int) error {
				ran = append(ran, n)
				if len(ran) == 1 {
					return WaitUntil(time.Now().Add(time.Hour), nil)
				}
				return nil
			}))
			if !worked || pollErr != nil {
				t.Fatal(worked, pollErr)
			}
		}
		poll()
		poll()
		query := "SELECT pending,failed FROM grail_jobs.batches WHERE id=$1"
		if isSQLite(db) {
			query = "SELECT pending,failed FROM grail_jobs_batches WHERE id=?1"
		}
		var pending, failed int
		check(t, record.ScanRow(ctx, db, query, []any{int64(id)}, &pending, &failed))
		if pending != 1 || failed != 0 {
			t.Fatal(pending, failed)
		}
		dueNow(t, db)
		poll()
		if !slices.Equal(ran, []int{1, 2, 1}) {
			t.Fatal(ran)
		}
	})
}

func TestUnclearCallOutranksWaiting(t *testing.T) {
	t.Parallel()
	bothEngines(t, func(t *testing.T, db record.DB) {
		ctx := t.Context()
		const q Queue[int] = "orders"
		check(t, q.Submit(ctx, db, 1))
		later := WaitUntil(time.Now().Add(time.Hour), errors.New("timeout"))
		if _, err := pollHandler(t, ctx, db, q.Handle(func(ctx context.Context, _ int64, _ int) error {
			return Once(ctx, db, "order:1", func(context.Context) error { return later })
		})); !errors.Is(err, ErrOutcomeUnknown) {
			t.Fatal(err)
		}
		if w := waitingJob(t, db); !w.failed {
			t.Fatalf("%+v", w)
		}
	})
}

// Once leaves no mark for a refused call, so the job can wait and make it later.
func TestRefusedCallCanWait(t *testing.T) {
	t.Parallel()
	bothEngines(t, func(t *testing.T, db record.DB) {
		ctx := t.Context()
		const q Queue[int] = "orders"
		check(t, q.Submit(ctx, db, 1))
		calls := 0
		handler := q.Handle(func(ctx context.Context, _ int64, _ int) error {
			return Once(ctx, db, "order:1", func(context.Context) error {
				if calls++; calls == 1 {
					return WaitUntil(time.Now().Add(time.Hour), NotApplied(errors.New("busy")))
				}
				return nil
			})
		})
		for range 2 {
			if worked, err := pollHandler(t, ctx, db, handler); !worked || err != nil {
				t.Fatal(worked, err)
			}
			dueNow(t, db)
		}
		if calls != 2 {
			t.Fatal(calls)
		}
	})
}

// Waiting doesn't give a named rule its attempts back.
func TestWaitUntilKeepsRuleCounts(t *testing.T) {
	t.Parallel()
	bothEngines(t, func(t *testing.T, db record.DB) {
		ctx := t.Context()
		const q Queue[int] = "orders"
		check(t, q.Submit(ctx, db, 1))
		broken := errors.New("broken")
		next := broken
		handler := Runner[int]{Queue: q, Rules: []Rule[int]{{Name: "broken", Attempts: 2, Match: func(err error) bool { return errors.Is(err, broken) }}}}.
			Handle(func(context.Context, int64, int) error { return next })
		for _, err := range []error{broken, WaitUntil(time.Now(), nil), broken} {
			next = err
			if worked, pollErr := pollHandler(t, ctx, db, handler); !worked || errors.Is(err, broken) != (pollErr != nil) {
				t.Fatal(worked, pollErr)
			}
			if w := waitingJob(t, db); w.counts != 1 {
				t.Fatalf("%+v", w)
			}
			dueNow(t, db)
		}
		if w := waitingJob(t, db); !w.failed || w.attempts != 2 {
			t.Fatalf("%+v", w)
		}
	})
}

func TestWaitingStepIsNoError(t *testing.T) {
	t.Parallel()
	wait := WaitUntil(time.Now(), errors.New("busy"))
	for want, cause := range map[slog.Level]error{slog.LevelInfo: wait, slog.LevelError: errors.Join(wait, ErrOutcomeUnknown)} {
		if got := (Event{Kind: StepFinished, Cause: cause}).logLevel(); got != want {
			t.Errorf("%v logs at %v", cause, got)
		}
	}
}
