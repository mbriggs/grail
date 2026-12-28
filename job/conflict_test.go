package job

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/mbriggs/grail/internal/jobrun"
	"github.com/mbriggs/grail/record"
)

func discardIf(yes bool) Conflict {
	if yes {
		return Discard
	}
	return Keep
}

func tableOf(db record.DB, name string) string {
	if isSQLite(db) {
		return "grail_jobs_" + name
	}
	return "grail_jobs." + name
}

func queued(t *testing.T, db record.DB) (n int) {
	t.Helper()
	check(t, record.ScanRow(t.Context(), db, "SELECT count(*) FROM "+tableOf(db, "pending"), nil, &n))
	return n
}

// A started job may have done part of its work. Its key must not delete it later.
func TestStartedJobSurvivesConflict(t *testing.T) {
	t.Parallel()
	const q Queue[string] = "work"
	key := Concurrency{Key: "one", OnConflict: Discard}
	broken := errors.New("broken")
	for _, tt := range []struct {
		name string
		stop func(cancel context.CancelCauseFunc) error
		then func(*testing.T, record.DB)
	}{
		{name: "retry", stop: func(context.CancelCauseFunc) error { return broken }},
		{name: "wait", stop: func(context.CancelCauseFunc) error { return WaitUntil(time.Now().Add(time.Hour), broken) }},
		{name: "shutdown", stop: func(cancel context.CancelCauseFunc) error { cancel(jobrun.ErrGraceExpired); return context.Canceled }, then: func(t *testing.T, db record.DB) {
			// It keeps its reservation. Let that run out.
			set := "reserved_until=clock_timestamp()"
			if isSQLite(db) {
				set = "reserved_until=0"
			}
			_, err := db.Exec(t.Context(), "UPDATE "+tableOf(db, "pending")+" SET "+set+" WHERE reserved_until IS NOT NULL")
			check(t, err)
		}},
	} {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			bothEngines(t, func(t *testing.T, db record.DB) {
				check(t, q.SubmitWith(t.Context(), db, "first", Options{Concurrency: key}))
				ctx, cancel := context.WithCancelCause(t.Context())
				defer cancel(nil)
				_, err := pollHandler(t, ctx, db, q.Handle(func(context.Context, int64, string) error { return tt.stop(cancel) }))
				if err != nil && !errors.Is(err, broken) && !errors.Is(err, context.Canceled) {
					t.Fatal(err)
				}
				if tt.then != nil {
					tt.then(t, db)
				}
				check(t, q.SubmitWith(t.Context(), db, "second", Options{Concurrency: Concurrency{Key: "one"}, Priority: -1}))
				var ran []string
				_, err = pollHandler(t, t.Context(), db, q.Handle(func(ctx context.Context, _ int64, name string) error {
					ran = append(ran, name)
					// The first job comes due while this one holds the key.
					query := "UPDATE grail_jobs.pending SET available_at=clock_timestamp() WHERE claim_token IS NULL"
					if isSQLite(db) {
						query = "UPDATE grail_jobs_pending SET available_at=" + sqliteNow + " WHERE token IS NULL"
					}
					_, dueErr := db.Exec(ctx, query)
					check(t, dueErr)
					_, pollErr := pollHandler(t, ctx, db, q.Handle(func(context.Context, int64, string) error {
						t.Error("two jobs at once")
						return nil
					}))
					return pollErr
				}))
				check(t, err)
				record := q.Handle(func(_ context.Context, _ int64, name string) error { ran = append(ran, name); return nil })
				_, err = pollHandler(t, t.Context(), db, record)
				check(t, err)
				if !slices.Equal(ran, []string{"second", "first"}) {
					t.Fatal(ran)
				}
				// A new job still follows its own choice.
				check(t, q.SubmitWith(t.Context(), db, "third", Options{Concurrency: Concurrency{Key: "one"}}))
				check(t, q.SubmitWith(t.Context(), db, "fourth", Options{Concurrency: key}))
				if n := queued(t, db); n != 1 {
					t.Fatal(n)
				}
			})
		})
	}
}

func TestDiscardIfWaiting(t *testing.T) {
	t.Parallel()
	const q Queue[string] = "sync"
	wake := Options{Concurrency: Concurrency{Key: "one", OnConflict: DiscardIfWaiting}}
	keep := Options{Concurrency: Concurrency{Key: "one"}}
	submit := func(q Queue[string], opts Options) func(*testing.T, record.DB) {
		return func(t *testing.T, db record.DB) { t.Helper(); check(t, q.SubmitWith(t.Context(), db, "old", opts)) }
	}
	fail := func(runner Runner[string], next error) func(*testing.T, record.DB) {
		return func(t *testing.T, db record.DB) {
			t.Helper()
			submit(q, keep)(t, db)
			own := runner
			own.Queue = q
			if _, err := pollHandler(t, t.Context(), db, own.Handle(func(context.Context, int64, string) error { return next })); err != nil && !errors.Is(err, next) {
				t.Fatal(err)
			}
		}
	}
	broken := errors.New("broken")
	for _, tt := range []struct {
		name  string
		setup func(*testing.T, record.DB)
		want  int // Jobs after one more.
	}{
		{"alone", func(*testing.T, record.DB) {}, 1},
		{"waiting", submit(q, keep), 1},
		{"waiting, may be dropped itself", submit(q, Options{Concurrency: Concurrency{Key: "one", OnConflict: Discard}}), 1},
		{"other key", submit(q, Options{Concurrency: Concurrency{Key: "two"}}), 2},
		{"no key", submit(q, Options{}), 2},
		{"other queue of the group", submit("other", Options{Concurrency: Concurrency{Key: "one", Group: "sync"}}), 2},
		{"scheduled", submit(q, Options{At: time.Now().Add(time.Hour), Concurrency: keep.Concurrency}), 2},
		{"may expire", submit(q, Options{StartWithin: time.Hour, Concurrency: keep.Concurrency}), 2},
		{"retry", fail(Runner[string]{}, broken), 2},
		{"retry that is due", func(t *testing.T, db record.DB) { fail(Runner[string]{}, broken)(t, db); dueNow(t, db) }, 2},
		{"wait that is due", func(t *testing.T, db record.DB) {
			fail(Runner[string]{}, WaitUntil(time.Now().Add(time.Hour), broken))(t, db)
			dueNow(t, db)
		}, 2},
		{"failed", fail(Runner[string]{Attempts: 1}, broken), 2},
		{"interrupted", func(t *testing.T, db record.DB) {
			submit(q, keep)(t, db)
			ctx, cancel := context.WithCancelCause(t.Context())
			_, err := pollHandler(t, ctx, db, q.Handle(func(context.Context, int64, string) error {
				cancel(jobrun.ErrGraceExpired)
				return context.Canceled
			}))
			if err != nil && !errors.Is(err, context.Canceled) {
				t.Fatal(err)
			}
		}, 2},
	} {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			bothEngines(t, func(t *testing.T, db record.DB) {
				tt.setup(t, db)
				check(t, q.SubmitWith(t.Context(), db, "new", wake))
				if n := queued(t, db); n != tt.want {
					t.Fatalf("%d jobs, want %d", n, tt.want)
				}
			})
		})
	}
}

// A running job doesn't count, not even for the job that it queues itself.
func TestDiscardIfWaitingBehindRunning(t *testing.T) {
	t.Parallel()
	bothEngines(t, func(t *testing.T, db record.DB) {
		const q Queue[int] = "sync"
		wake := Options{Concurrency: Concurrency{Key: "one", OnConflict: DiscardIfWaiting}}
		check(t, q.SubmitWith(t.Context(), db, 1, wake))
		var ran []int
		_, err := pollHandler(t, t.Context(), db, q.Handle(func(ctx context.Context, _ int64, n int) error {
			ran = append(ran, n)
			for i := 2; i < 5; i++ {
				check(t, q.SubmitWith(ctx, db, i, wake))
			}
			return nil
		}))
		check(t, err)
		rest := q.Handle(func(_ context.Context, _ int64, n int) error { ran = append(ran, n); return nil })
		for {
			worked, err := pollHandler(t, t.Context(), db, rest)
			check(t, err)
			if !worked {
				break
			}
		}
		if !slices.Equal(ran, []int{1, 2}) {
			t.Fatal(ran)
		}
	})
}

// Every way to queue several jobs follows the same rule.
func TestDiscardIfWaitingTogether(t *testing.T) {
	t.Parallel()
	bothEngines(t, func(t *testing.T, db record.DB) {
		ctx := t.Context()
		const q Queue[int] = "sync"
		wake := Options{Concurrency: Concurrency{Key: "one", OnConflict: DiscardIfWaiting}}
		entries := []Entry[int]{{Value: 1, Options: wake}, {Value: 2, Options: wake}, {Value: 3}}
		for i := range 3000 {
			entries = append(entries, Entry[int]{Value: 10 + i, Options: Options{Concurrency: Concurrency{Key: fmt.Sprint(i), OnConflict: DiscardIfWaiting}}})
		}
		for range 2 {
			check(t, db.Transaction(ctx, func(tx record.Tx) error { return q.EnqueueBatch(ctx, tx, entries) }))
			check(t, db.Transaction(ctx, func(tx record.Tx) error { return q.EnqueueAllWith(ctx, tx, []int{4, 5}, wake) }))
		}
		if n := queued(t, db); n != 1+2+3000 {
			t.Fatal(n)
		}
	})
}

func TestDiscardIfWaitingRefusals(t *testing.T) {
	t.Parallel()
	bothEngines(t, func(t *testing.T, db record.DB) {
		ctx := t.Context()
		const q Queue[int] = "sync"
		wake := Concurrency{Key: "one", OnConflict: DiscardIfWaiting}
		id, err := StartBatch(ctx, db, BatchOptions{}, func(tx record.Tx, id BatchID) error {
			return q.EnqueueWith(ctx, tx, 1, Options{Batch: id})
		})
		check(t, err)
		before := queued(t, db)
		many, group, unknown, bare := wake, wake, wake, wake
		many.Limit, group.Group, unknown.OnConflict, bare.Key = 2, "other", 9, ""
		for name, opts := range map[string]Options{
			"limit": {Concurrency: many}, "group": {Concurrency: group}, "unknown": {Concurrency: unknown}, "no key": {Concurrency: bare},
			"at": {Concurrency: wake, At: time.Now()}, "start": {Concurrency: wake, StartWithin: time.Hour}, "batch": {Concurrency: wake, Batch: id},
		} {
			for way, enqueue := range map[string]func(record.Tx) error{
				"one":     func(tx record.Tx) error { return q.EnqueueWith(ctx, tx, 1, opts) },
				"all":     func(tx record.Tx) error { return q.EnqueueAllWith(ctx, tx, []int{1, 2}, opts) },
				"entries": func(tx record.Tx) error { return q.EnqueueBatch(ctx, tx, []Entry[int]{{Value: 1, Options: opts}}) },
			} {
				if err := db.Transaction(ctx, func(tx record.Tx) error { return enqueue(tx) }); err == nil {
					t.Errorf("%s was accepted by %s", name, way)
				}
			}
			if _, err := Recurring("sync", "@daily", q, 1, opts); err == nil {
				t.Errorf("%s was accepted by Recurring", name)
			}
		}
		if _, err := Callback(Queue[BatchNotification[int]]("notes"), 1, Options{Concurrency: wake}); err == nil {
			t.Error("accepted by Callback")
		}
		if _, err := StartBatch(ctx, db, BatchOptions{OnFinish: BatchCallback{Queue: "notes", Concurrency: wake}}, func(record.Tx, BatchID) error { return nil }); err == nil {
			t.Error("accepted by a callback without arguments")
		}
		group.Group = string(q)
		check(t, q.SubmitWith(ctx, db, 1, Options{Concurrency: group}))
		if n := queued(t, db); n != before+1 {
			t.Fatal(n)
		}
	})
}

// A task keeps its own setting, however its job is queued.
func TestRecurringDiscardIfWaiting(t *testing.T) {
	t.Parallel()
	eachEngine(t, func(t *testing.T, e engine, db record.DB) {
		ctx := t.Context()
		const q Queue[int] = "sync"
		wake := Options{Concurrency: Concurrency{Key: "one", OnConflict: DiscardIfWaiting}}
		task, err := Recurring("wake", "@daily", q, 1, wake)
		check(t, err)
		hook := q.WithEnqueueHook(func(ctx context.Context, _ record.Tx, _ *Entry[int], next Next) error { return next(ctx) })
		own := q.WithEnqueueHook(func(ctx context.Context, _ record.Tx, e *Entry[int], next Next) error {
			e.Options.Concurrency = wake.Concurrency
			return next(ctx)
		})
		for _, producers := range [][]ScheduledProducer{nil, {hook.Scheduled()}, {own.Scheduled()}} {
			s := Scheduler{Static: []Task{task}, Producers: producers}
			check(t, s.Sync(ctx, db))
			for i, want := range []int{1, 0} {
				_, err = db.Exec(ctx, e.overdue)
				check(t, err)
				_, err = db.Exec(ctx, "DELETE FROM "+tableOf(db, "recurring_executions"))
				check(t, err)
				n, tickErr := s.Tick(ctx, db)
				check(t, tickErr)
				if n != want || queued(t, db) != 1 {
					t.Fatalf("tick %d: %d admitted, %d queued", i, n, queued(t, db))
				}
			}
			_, admitted, runErr := s.RunNow(ctx, db, "wake")
			check(t, runErr)
			if admitted || queued(t, db) != 1 {
				t.Fatal("RunNow queued another job")
			}
			_, err = db.Exec(ctx, "DELETE FROM "+tableOf(db, "pending"))
			check(t, err)
		}
	})
}

// A hook doesn't see the settings that its task has stored. Together they can be a
// combination that Go refuses, and then the run is kept.
func TestRecurringHookKeepsRun(t *testing.T) {
	t.Parallel()
	wake := Concurrency{Key: "one", OnConflict: DiscardIfWaiting}
	for _, tt := range []struct {
		name string
		task Options
		hook func(*Options)
	}{
		{"later", Options{Concurrency: wake}, func(o *Options) { o.At = time.Now().Add(time.Hour) }},
		{"limit from the hook", Options{Concurrency: wake}, func(o *Options) { o.StartWithin = time.Hour }},
		{"limit from the task", Options{StartWithin: time.Hour}, func(o *Options) { o.Concurrency = wake }},
	} {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			eachEngine(t, func(t *testing.T, e engine, db record.DB) {
				ctx := t.Context()
				const q Queue[int] = "sync"
				check(t, q.SubmitWith(ctx, db, 0, Options{Concurrency: Concurrency{Key: "one"}}))
				task, err := Recurring("wake", "@daily", q, 1, tt.task)
				check(t, err)
				producer := q.WithEnqueueHook(func(ctx context.Context, _ record.Tx, e *Entry[int], next Next) error {
					tt.hook(&e.Options)
					return next(ctx)
				})
				s := Scheduler{Static: []Task{task}, Producers: []ScheduledProducer{producer.Scheduled()}}
				check(t, s.Sync(ctx, db))
				_, err = db.Exec(ctx, e.overdue)
				check(t, err)
				if n, tickErr := s.Tick(ctx, db); n != 1 || tickErr != nil || queued(t, db) != 2 {
					t.Fatal(n, tickErr, queued(t, db))
				}
			})
		})
	}
}

// Whoever changes the state and enqueues in one transaction gets a job that sees the change.
func TestDiscardIfWaitingMissesNothing(t *testing.T) {
	t.Parallel()
	bothEngines(t, func(t *testing.T, db record.DB) {
		ctx := t.Context()
		const q Queue[int] = "sync"
		_, err := db.Exec(ctx, "CREATE TABLE edits (id integer PRIMARY KEY, n integer NOT NULL)")
		check(t, err)
		const writers, edits = 4, 40
		for id := range writers {
			_, err = db.Exec(ctx, fmt.Sprintf("INSERT INTO edits VALUES(%d,0)", id))
			check(t, err)
		}
		wake := Options{Concurrency: Concurrency{Key: "one", OnConflict: DiscardIfWaiting}}
		var seen, runs, running atomic.Int64
		handler := q.Handle(func(ctx context.Context, _ int64, _ int) error {
			if running.Add(1) > 1 {
				t.Error("two jobs at once")
			}
			defer running.Add(-1)
			runs.Add(1)
			var n int64
			err := record.ScanRow(ctx, db, "SELECT sum(n) FROM edits", nil, &n)
			seen.Store(n)
			return err
		})
		var writing, working sync.WaitGroup
		var done atomic.Bool
		for id := range writers {
			writing.Go(func() {
				for range edits {
					if err := db.Transaction(ctx, func(tx record.Tx) error {
						if _, err := tx.Exec(ctx, fmt.Sprintf("UPDATE edits SET n=n+1 WHERE id=%d", id)); err != nil {
							return err
						}
						return q.EnqueueWith(ctx, tx, 0, wake)
					}); err != nil {
						t.Error(err)
						return
					}
				}
			})
		}
		for range 3 {
			working.Go(func() {
				for {
					last := done.Load()
					worked, err := pollHandler(t, ctx, db, handler)
					if err != nil {
						t.Error(err)
						return
					}
					if !worked && last {
						return
					}
				}
			})
		}
		writing.Wait()
		done.Store(true)
		working.Wait()
		if n := queued(t, db); n != 0 || seen.Load() != writers*edits {
			t.Fatalf("the last of %d jobs saw %d of %d edits, %d jobs left", runs.Load(), seen.Load(), writers*edits, n)
		}
		t.Logf("%d edits, %d jobs", writers*edits, runs.Load())
	})
}
