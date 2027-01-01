package job

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"testing"
	"time"

	jobadmin "github.com/mbriggs/grail/job/admin"
	"github.com/mbriggs/grail/record"
)

// startBy reads the limit of each pending job, in seconds after the time it counts from.
func startBy(t *testing.T, db record.DB) []*float64 {
	t.Helper()
	query := "SELECT extract(epoch FROM start_by-scheduled_at)::float8 FROM grail_jobs.pending ORDER BY id"
	if isSQLite(db) {
		query = "SELECT (start_by-scheduled_at)/1000.0 FROM grail_jobs_pending ORDER BY id"
	}
	limits, err := record.Collect(t.Context(), db, query, nil, record.RowTo[*float64])
	check(t, err)
	return limits
}

func makeLate(t *testing.T, db record.DB) {
	t.Helper()
	query := "UPDATE grail_jobs.pending SET start_by=clock_timestamp()-interval '1 second'"
	if isSQLite(db) {
		query = "UPDATE grail_jobs_pending SET start_by=" + sqliteNow + "-1000"
	}
	_, err := db.Exec(t.Context(), query)
	check(t, err)
}

func dueNow(t *testing.T, db record.DB) {
	t.Helper()
	query := "UPDATE grail_jobs.pending SET available_at=clock_timestamp()"
	if isSQLite(db) {
		query = "UPDATE grail_jobs_pending SET available_at=" + sqliteNow
	}
	_, err := db.Exec(t.Context(), query)
	check(t, err)
}

func TestStartWithinIsStored(t *testing.T) {
	t.Parallel()
	bothEngines(t, func(t *testing.T, db record.DB) {
		ctx := t.Context()
		const q Queue[int] = "codes"
		limited := Options{StartWithin: 10 * time.Minute}
		later := Options{StartWithin: 10 * time.Minute, At: time.Now().Add(time.Hour)}
		keyed := Options{StartWithin: 10 * time.Minute, Concurrency: Concurrency{Key: "a", Limit: 1, Duration: time.Minute}}
		check(t, db.Transaction(ctx, func(tx record.Tx) error {
			return errors.Join(
				q.EnqueueWith(ctx, tx, 1, limited), q.EnqueueWith(ctx, tx, 2, later), q.EnqueueWith(ctx, tx, 3, keyed),
				q.EnqueueAllWith(ctx, tx, []int{4, 5}, limited), q.EnqueueAllWith(ctx, tx, []int{6}, later),
				q.EnqueueBatch(ctx, tx, []Entry[int]{{Value: 7, Options: limited}, {Value: 8, Options: later}, {Value: 9}}),
				q.Enqueue(ctx, tx, 10))
		}))
		limits := startBy(t, db)
		if len(limits) != 10 {
			t.Fatal(limits)
		}
		for i, limit := range limits {
			if i >= 8 {
				if limit != nil {
					t.Errorf("job %d has a limit of %v", i+1, *limit)
				}
			} else if limit == nil || *limit < 599.9 || *limit > 600.1 {
				t.Errorf("job %d has another limit", i+1)
			}
		}
		for _, enqueue := range []func(record.Tx, Options) error{
			func(tx record.Tx, o Options) error { return q.EnqueueWith(ctx, tx, 1, o) },
			func(tx record.Tx, o Options) error { return q.EnqueueAllWith(ctx, tx, []int{1, 2}, o) },
			func(tx record.Tx, o Options) error {
				return q.EnqueueBatch(ctx, tx, []Entry[int]{{Value: 1, Options: o}})
			},
		} {
			if err := db.Transaction(ctx, func(tx record.Tx) error { return enqueue(tx, Options{StartWithin: -1}) }); err == nil {
				t.Error("accepted a negative limit")
			}
		}
		if _, err := Recurring("codes", "@daily", q, 1, Options{StartWithin: -1}); err == nil {
			t.Error("accepted a negative limit for a task")
		}
	})
}

// A late job doesn't run, whatever the rules say, and a late retry doesn't either.
func TestLateJobIsDropped(t *testing.T) {
	t.Parallel()
	bothEngines(t, func(t *testing.T, db record.DB) {
		for _, tt := range []struct {
			name string
			tx   bool
			runs int
		}{{"first attempt", false, 0}, {"retry", false, 1}, {"transactional", true, 0}} {
			ctx, q := t.Context(), Queue[int]("codes")
			runs, stops := 0, []Stop{}
			r := Runner[int]{Queue: q, Rules: []Rule[int]{{Name: "any", Match: func(error) bool { return true }, Attempts: 9, Wait: Fixed(0, 0)}},
				OnStop: func(_ context.Context, _ record.Tx, _ *int, s Stop) error { stops = append(stops, s); return nil }}
			handler := r.Handle(func(context.Context, int64, int) error { runs++; return errors.New("busy") })
			if tt.tx {
				handler = r.HandleTx(func(context.Context, record.Tx, int64, int) error { runs++; return nil })
			}
			check(t, q.SubmitWith(ctx, db, 1, Options{StartWithin: time.Minute}))
			for range tt.runs {
				if worked, err := pollHandler(t, ctx, db, handler); !worked || err == nil {
					t.Fatal(tt.name, worked, err)
				}
			}
			makeLate(t, db)
			dueNow(t, db)
			if worked, err := pollHandler(t, ctx, db, handler); !worked || err != nil {
				t.Fatal(tt.name, worked, err)
			}
			if stats, err := q.Stats(ctx, db); err != nil || stats != (Stats{}) {
				t.Fatal(tt.name, stats, err)
			}
			if runs != tt.runs || len(stops) != 1 || !errors.Is(stops[0].Cause, ErrExpired) || !stops[0].Discarded {
				t.Fatal(tt.name, runs, stops)
			}
		}
	})
}

// Nobody can say that a dropped job succeeded, so its batch counts a failure.
func TestLateJobInBatchFails(t *testing.T) {
	t.Parallel()
	bothEngines(t, func(t *testing.T, db record.DB) {
		ctx := t.Context()
		const q Queue[int] = "codes"
		id, err := StartBatch(ctx, db, BatchOptions{}, func(tx record.Tx, id BatchID) error {
			return q.EnqueueWith(ctx, tx, 1, Options{StartWithin: time.Minute, Batch: id})
		})
		check(t, err)
		makeLate(t, db)
		handler := q.Handle(func(context.Context, int64, int) error { t.Error("ran"); return nil })
		if _, pollErr := pollHandler(t, ctx, db, handler); !errors.Is(pollErr, ErrExpired) {
			t.Fatal(pollErr)
		}
		b, err := jobadmin.Batch(ctx, db, id)
		if err != nil || b.Failed != 1 || b.Completed != 0 {
			t.Fatal(b, err)
		}
	})
}

// The first step is done, so dropping the rest would leave half of the work.
func TestStartedStepsOutliveLimit(t *testing.T) {
	t.Parallel()
	bothEngines(t, func(t *testing.T, db record.DB) {
		ctx := t.Context()
		const q Queue[int] = "codes"
		first, second := 0, 0
		r := Runner[int]{Queue: q, Resume: &ResumePolicy[int]{Wait: func(int, error) time.Duration { return 0 }}}
		handler := r.Handle(func(ctx context.Context, _ int64, _ int) error {
			if err := (Step{Name: "first"}).Run(ctx, func() error { first++; return nil }); err != nil {
				return err
			}
			return Step{Name: "second"}.Run(ctx, func() error {
				if second++; second == 1 {
					return errors.New("busy")
				}
				return nil
			})
		})
		check(t, q.SubmitWith(ctx, db, 1, Options{StartWithin: time.Minute}))
		for range 2 {
			if worked, err := pollHandler(t, ctx, db, handler); !worked || err != nil {
				t.Fatal(worked, err)
			}
			if first == 1 && second == 1 {
				makeLate(t, db)
				dueNow(t, db)
			}
		}
		if first != 1 || second != 2 {
			t.Fatal(first, second)
		}
	})
}

// A scheduler that was away queues the missed run late. The limit counts from the time in
// the schedule, and RunNow has no such time.
func TestStartWithinOfTask(t *testing.T) {
	t.Parallel()
	const q Queue[int] = "nightly"
	hook := func(ctx context.Context, _ record.Tx, _ *Entry[int], next Next) error { return next(ctx) }
	delay := func(ctx context.Context, _ record.Tx, e *Entry[int], next Next) error {
		e.Options.At = time.Now().Add(-time.Minute)
		return next(ctx)
	}
	for name, s := range map[string]Scheduler{"plain": {}, "with a hook": {Producers: []ScheduledProducer{q.WithEnqueueHook(hook).Scheduled()}},
		"with a hook that sets At": {Producers: []ScheduledProducer{q.WithEnqueueHook(delay).Scheduled()}}} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			bothEngines(t, func(t *testing.T, db record.DB) {
				ctx := t.Context()
				// At no time of day may it also come due within the two hours before now.
				daily := fmt.Sprintf("0 %d * * *", time.Now().UTC().Add(12*time.Hour).Hour())
				task, err := Recurring("report", daily, q, 1, Options{StartWithin: time.Hour})
				check(t, err)
				s := s
				s.Static = []Task{task}
				check(t, s.Sync(ctx, db))
				missed := "UPDATE grail_jobs.recurring_tasks SET next_at=date_trunc('second',clock_timestamp())-interval '2 hours'"
				if isSQLite(db) {
					missed = "UPDATE grail_jobs_recurring_tasks SET next_at=" + sqliteNow + "-7200000"
				}
				_, err = db.Exec(ctx, missed)
				check(t, err)
				if _, err = s.Tick(ctx, db); err != nil {
					t.Fatal(err)
				}
				if _, admitted, runErr := s.RunNow(ctx, db, "report"); runErr != nil || !admitted {
					t.Fatal(admitted, runErr)
				}
				limits := startBy(t, db)
				if len(limits) != 2 || limits[0] == nil || limits[1] == nil || *limits[0] > -3500 || *limits[0] < -3700 || *limits[1] < 3590 || *limits[1] > 3670 {
					t.Fatal(limits)
				}
			})
		})
	}
}

// A dropped callback would leave its batch without the work that follows it.
func TestCallbackRefusesStartWithin(t *testing.T) {
	t.Parallel()
	bothEngines(t, func(t *testing.T, db record.DB) {
		ctx := t.Context()
		const done Queue[BatchResult] = "done"
		producer := done.WithEnqueueHook(func(ctx context.Context, _ record.Tx, e *Entry[BatchResult], next Next) error {
			e.Options.StartWithin = time.Minute
			return next(ctx)
		})
		if _, err := Callback(Queue[BatchNotification[int]]("other"), 1, Options{StartWithin: time.Minute}); err == nil {
			t.Error("accepted a limit that nothing would keep")
		}
		_, err := StartBatch(ctx, db, BatchOptions{OnFinish: BatchCallback{Queue: done, RequireProducer: true}}, nil)
		check(t, err)
		poll, err := BatchCallbacks(db, ForCallbacks(producer))
		check(t, err)
		if _, pollErr := poll(ctx); pollErr == nil || !strings.Contains(pollErr.Error(), "StartWithin") {
			t.Fatal(pollErr)
		}
	})
}

// The worker died during the call. Dropping the job would hide that nobody knows whether
// the mail went out.
func TestLateJobWithUnclearCallFails(t *testing.T) {
	t.Parallel()
	bothEngines(t, func(t *testing.T, db record.DB) {
		ctx := t.Context()
		const q Queue[int] = "codes"
		check(t, q.SubmitWith(ctx, db, 1, Options{StartWithin: time.Minute}))
		runs := 0
		handler := q.Handle(func(ctx context.Context, _ int64, _ int) error {
			runs++
			_, _, err := effect{db: db, key: "mail:1", attempt: "lost"}.begin(ctx)
			check(t, err)
			return errors.New("the worker stops here")
		})
		if _, err := pollHandler(t, ctx, db, handler); err == nil {
			t.Fatal("the first attempt succeeded")
		}
		makeLate(t, db)
		dueNow(t, db)
		if _, err := pollHandler(t, ctx, db, handler); !errors.Is(err, ErrOutcomeUnknown) || !errors.Is(err, ErrExpired) || runs != 1 {
			t.Fatal(err, runs)
		}
		if stats, err := q.Stats(ctx, db); err != nil || stats.Failed != 1 {
			t.Fatal(stats, err)
		}
	})
}

// A person who retries a failed job wants it to run, however late it is.
func TestRetryClearsLimit(t *testing.T) {
	t.Parallel()
	bothEngines(t, func(t *testing.T, db record.DB) {
		ctx := t.Context()
		const q Queue[int] = "codes"
		runs := 0
		handler := Runner[int]{Queue: q, Attempts: 1}.Handle(func(context.Context, int64, int) error {
			if runs++; runs == 1 {
				return errors.New("busy")
			}
			return nil
		})
		check(t, q.SubmitWith(ctx, db, 1, Options{StartWithin: time.Minute}))
		if _, err := pollHandler(t, ctx, db, handler); err == nil {
			t.Fatal("the first attempt succeeded")
		}
		makeLate(t, db)
		failed, err := q.Failures(ctx, db, 0, 1)
		if err != nil || len(failed) != 1 {
			t.Fatal(failed, err)
		}
		if n, retryErr := q.Retry(ctx, db, failed[0].ID); n != 1 || retryErr != nil {
			t.Fatal(n, retryErr)
		}
		if worked, pollErr := pollHandler(t, ctx, db, handler); !worked || pollErr != nil || runs != 2 {
			t.Fatal(worked, pollErr, runs)
		}
	})
}

// A new web process may start before the last migrations. Only jobs that use them need them.
func TestEnqueueBeforeMigrations(t *testing.T) {
	t.Parallel()
	bothEngines(t, func(t *testing.T, db record.DB) {
		ctx := t.Context()
		const q Queue[int] = "codes"
		drop := []string{
			"DROP TRIGGER mark_claimed ON grail_jobs.pending", "ALTER TABLE grail_jobs.pending DROP COLUMN start_by, DROP COLUMN claimed_at, DROP COLUMN discard_if_waiting",
			"CREATE OR REPLACE FUNCTION grail_jobs.admit_ready() RETURNS trigger LANGUAGE plpgsql AS 'BEGIN RETURN NULL; END'",
		}
		if isSQLite(db) {
			drop = []string{
				"DROP TRIGGER grail_jobs_register", "DROP TRIGGER grail_jobs_mark_claimed",
				"ALTER TABLE grail_jobs_pending DROP COLUMN start_by", "ALTER TABLE grail_jobs_pending DROP COLUMN claimed_at",
			}
		}
		for _, statement := range drop {
			_, err := db.Exec(ctx, statement)
			check(t, err)
		}
		check(t, q.SubmitWith(ctx, db, 0, Options{Concurrency: Concurrency{Key: "other", OnConflict: Discard}}))
		keyed := Options{Concurrency: Concurrency{Key: "printer"}}
		check(t, q.Submit(ctx, db, 1))
		check(t, q.SubmitWith(ctx, db, 2, keyed))
		check(t, db.Transaction(ctx, func(tx record.Tx) error {
			return errors.Join(q.EnqueueAllWith(ctx, tx, []int{3, 4}, Options{}), q.EnqueueBatch(ctx, tx, []Entry[int]{{Value: 5, Options: keyed}}))
		}))
		if err := q.SubmitWith(ctx, db, 6, Options{StartWithin: time.Minute}); err == nil {
			t.Fatal("queued a job without its limit")
		}
	})
}
