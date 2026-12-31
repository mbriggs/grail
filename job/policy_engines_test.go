package job

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/mbriggs/grail/record"
	"github.com/mbriggs/grail/report"
)

// endWaits ends every wait. late also lets the time to start by run out.
func endWaits(t *testing.T, e engine, db record.DB, late bool) {
	t.Helper()
	table, now, before := "grail_jobs.pending", "statement_timestamp()", "statement_timestamp()-interval '1 second'"
	if e.name == "sqlite" {
		table, now, before = "grail_jobs_pending", sqliteNow, sqliteNow+"-1000"
	}
	_, err := db.Exec(t.Context(), "UPDATE "+table+" SET available_at="+now+" WHERE failed_at IS NULL")
	check(t, err)
	if late {
		_, err = db.Exec(t.Context(), "UPDATE "+table+" SET start_by="+before)
		check(t, err)
	}
}

// Both engines have to decide alike about a failed job, and store the same.
func TestEnginesResolveFailures(t *testing.T) {
	t.Parallel()
	const q, slow Queue[int] = "reports", "slow"
	errWaits := errors.New("wait an hour from the start of the attempt")
	offline, broken := errors.New("offline"), errors.New("broken")
	is := func(target error) func(error) bool { return func(err error) bool { return errors.Is(err, target) } }
	always := func(error) bool { return true }
	hour := Fixed(time.Hour, 0)
	settle := func(context.Context, record.Tx, *int, Stop) error { return nil }
	low := int32(7)
	for name, tc := range map[string]struct {
		runner  Runner[int]
		fail    []error // One for each attempt.
		options Options
		stored  string // Changes the job before it starts.
		invalid bool
		late    bool
		batched bool
		want    []string
	}{
		"a rule": {
			runner: Runner[int]{Rules: []Rule[int]{{Name: "network", Match: is(offline), Attempts: 2, Wait: hour, Queue: slow, Priority: &low, Report: true}}},
			fail:   []error{offline, offline},
			want: []string{
				"retry_scheduled by network, reported true, then scheduled on slow after 1 with priority 7 in 1h0m0s",
				"failed by network, reported false, then failed on slow after 2 with priority 7 in 0s",
			},
		},
		"a rule with a callback": {
			runner: Runner[int]{Rules: []Rule[int]{{Name: "network", Match: is(offline), Attempts: 1, Handle: settle}}},
			fail:   []error{offline},
			want:   []string{"discarded by network, then gone"},
		},
		"a rule that discards": {
			runner: Runner[int]{Rules: []Rule[int]{{Match: is(offline), Discard: true, Report: true}}},
			fail:   []error{offline},
			want:   []string{"discarded by , reported true, then gone"},
		},
		"no rule": {
			runner: Runner[int]{Attempts: 2, Wait: time.Hour, Rules: []Rule[int]{{Name: "network", Match: is(offline)}}},
			fail:   []error{broken, broken},
			want: []string{
				"retry_scheduled by , then scheduled on reports after 1 with priority 0 in 1h0m0s",
				"failed by , reported false, then failed on reports after 2 with priority 0 in 0s",
			},
		},
		"separate budgets": {
			runner: Runner[int]{Attempts: 2, Wait: time.Hour, Rules: []Rule[int]{{Name: "network", Match: is(offline), Attempts: 2, Wait: hour}}},
			fail:   []error{offline, broken, broken},
			want: []string{
				"retry_scheduled by network, then scheduled on reports after 1 with priority 0 in 1h0m0s",
				"retry_scheduled by , then scheduled on reports after 2 with priority 0 in 1h0m0s",
				"failed by , reported false, then failed on reports after 3 with priority 0 in 0s",
			},
		},
		"a wait": {
			runner: Runner[int]{Attempts: 1, Rules: []Rule[int]{{Match: always, Discard: true}}},
			fail:   []error{errWaits, nil},
			want: []string{
				"deferred by , then scheduled on reports after 0 with priority 0 in 1h0m0s",
				"completed by , then gone",
			},
		},
		"an unknown outcome": {
			runner: Runner[int]{Rules: []Rule[int]{{Name: "all", Match: always}}},
			fail:   []error{fmt.Errorf("%w: %w", ErrOutcomeUnknown, offline)},
			want:   []string{"failed by , reported false, then failed on reports after 1 with priority 0 in 0s"},
		},
		"an invalid step": {
			fail: []error{ErrInvalidStep},
			want: []string{"failed by , reported false, then failed on reports after 1 with priority 0 in 0s"},
		},
		"an invalid payload": {
			invalid: true, fail: []error{nil},
			want: []string{"failed by , reported false, then failed on reports after 1 with priority 0 in 0s"},
		},
		"a negative delay": {
			runner: Runner[int]{Rules: []Rule[int]{{Name: "network", Match: always, Wait: Fixed(-1, 0)}}},
			fail:   []error{offline},
			want:   []string{"failed by network, reported false, then failed on reports after 1 with priority 0 in 0s"},
		},
		"a rule that panics": {
			runner: Runner[int]{Rules: []Rule[int]{{Name: "network", Match: func(error) bool { panic("no") }}}},
			fail:   []error{offline},
			want:   []string{"failed by , reported false, then failed on reports after 1 with priority 0 in 0s"},
		},
		"a hook's veto": {
			runner: Runner[int]{AroundPerform: func(context.Context, record.Tx, *int, Next) error { return nil }, Rules: []Rule[int]{{Name: "all", Match: always}}},
			fail:   []error{nil},
			want:   []string{"discarded by , then gone"},
		},
		"too late": {
			options: Options{StartWithin: time.Hour}, late: true, fail: []error{nil},
			want: []string{"discarded by , then gone"},
		},
		"too late in a batch": {
			options: Options{StartWithin: time.Hour}, late: true, batched: true, fail: []error{nil},
			want: []string{"failed by , reported false, then failed on reports after 1 with priority 0 in 0s"},
		},
		"a worker that died": {
			runner: Runner[int]{Attempts: 1, Rules: []Rule[int]{{Name: "all", Match: always}}},
			stored: "attempts=1", fail: []error{nil},
			want: []string{"failed by , reported false, then failed on reports after 2 with priority 0 in 0s"},
		},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			eachEngine(t, func(t *testing.T, e engine, db record.DB) {
				var trace string
				ctx := WithObserver(t.Context(), func(_ context.Context, e Event) {
					if e.JobID != 0 && !slices.Contains([]EventKind{Claim, Started, BatchProgress, FinishBatch}, e.Kind) {
						trace += fmt.Sprintf("%s by %s", e.Kind, e.Rule)
					}
				})
				reports := ""
				ctx = report.WithSubscriber(ctx, "test", func(_ context.Context, r report.Event) { reports += fmt.Sprintf(", reported %t", r.Handled) })
				submit := func(tx record.Tx, batch BatchID) error {
					options := tc.options
					options.Batch = batch
					if tc.invalid {
						return Queue[string](q).EnqueueWith(ctx, tx, "tea", options)
					}
					return q.EnqueueWith(ctx, tx, 1, options)
				}
				if tc.batched {
					_, err := StartBatch(ctx, db, BatchOptions{}, submit)
					check(t, err)
				} else {
					check(t, db.Transaction(ctx, func(tx record.Tx) error { return submit(tx, 0) }))
				}
				if tc.stored != "" {
					_, err := db.Exec(ctx, map[string]string{"postgres": "UPDATE grail_jobs.pending SET ", "sqlite": "UPDATE grail_jobs_pending SET "}[e.name]+tc.stored)
					check(t, err)
				}
				var got []string
				for _, failure := range tc.fail {
					endWaits(t, e, db, tc.late)
					trace, reports = "", ""
					for _, queue := range []Queue[int]{q, slow} {
						runner := tc.runner
						runner.Queue = queue
						poll, err := runner.Handle(func(context.Context, int64, int) error {
							if errors.Is(failure, errWaits) {
								return WaitUntil(time.Now().Add(time.Hour), offline)
							}
							return failure
						}).Poll(db)
						check(t, err)
						if worked, _ := poll(ctx); worked { //nolint:errcheck // The events and reports have it.
							break
						}
					}
					left, err := List(ctx, db, Filter{}, Located{}, 2)
					check(t, err)
					after := "gone"
					if len(left) == 1 {
						job, wait := left[0], time.Duration(0)
						if job.State == StateScheduled {
							wait = time.Until(job.DueAt).Round(time.Minute)
						}
						after = fmt.Sprintf("%s on %s after %d with priority %d in %s", job.State, job.Queue, job.Attempts, job.Priority, wait)
					}
					got = append(got, trace+reports+", then "+after)
				}
				if !slices.Equal(got, tc.want) {
					t.Errorf("got  %q\nwant %q", got, tc.want)
				}
			})
		})
	}
}

// Five attempts have to outlast a short outage, with or without a rule.
func TestEnginesDefaultDelays(t *testing.T) {
	t.Parallel()
	eachEngine(t, func(t *testing.T, e engine, db record.DB) {
		for _, rules := range [][]Rule[int]{nil, {{Name: "all", Match: func(error) bool { return true }}}} {
			const q Queue[int] = "reports"
			var waits []time.Duration
			ctx := WithObserver(t.Context(), func(_ context.Context, e Event) {
				if e.Kind == RetryScheduled || e.Kind == Failed {
					waits = append(waits, e.Wait)
				}
			})
			poll, err := Runner[int]{Queue: q, Rules: rules}.Handle(func(context.Context, int64, int) error { return errors.New("offline") }).Poll(db)
			check(t, err)
			check(t, q.Submit(ctx, db, 1))
			for i := range 5 {
				endWaits(t, e, db, false)
				before := time.Now()
				if worked, _ := poll(ctx); !worked { //nolint:errcheck // It always fails.
					t.Fatal("the job is gone")
				}
				after := time.Now()
				left, listErr := List(ctx, db, Filter{}, Located{}, 1)
				check(t, listErr)
				if len(left) != 1 || len(waits) != i+1 {
					t.Fatal(left, waits)
				}
				const rounding = 50 * time.Millisecond
				if due := left[0].DueAt; i < 4 && (due.Before(before.Add(waits[i]-rounding)) || due.After(after.Add(waits[i]+rounding))) {
					t.Errorf("retry %d is stored for %s, want %s after %s", i+1, due, waits[i], before)
				}
			}
			if len(waits) != 5 || waits[4] != 0 {
				t.Fatal(waits)
			}
			for i, least := range []time.Duration{3 * time.Second, 18 * time.Second, 83 * time.Second, 258 * time.Second} {
				if most := least + least*15/100; waits[i] < least || waits[i] > most {
					t.Errorf("retry %d waits %s, want %s to %s", i+1, waits[i], least, most)
				}
			}
			failures, err := q.Failures(ctx, db, 0, 1)
			check(t, err)
			_, err = q.Discard(ctx, db, failures[0].ID)
			check(t, err)
		}
	})
}

// A job can wait minutes for its retry, which mustn't hold up the others with its key.
func TestEnginesRetryFreesKey(t *testing.T) {
	t.Parallel()
	eachEngine(t, func(t *testing.T, e engine, db record.DB) {
		ctx := t.Context()
		const q Queue[int] = "syncs"
		var ran []int
		poll, err := Runner[int]{Queue: q, Wait: time.Hour}.Handle(func(_ context.Context, _ int64, n int) error {
			ran = append(ran, n)
			if len(ran) == 1 {
				return errors.New("offline")
			}
			return nil
		}).Poll(db)
		check(t, err)
		for n := range 2 {
			check(t, q.SubmitWith(ctx, db, n+1, Options{Concurrency: Concurrency{Key: "catalog"}}))
		}
		for range 3 {
			_, _ = poll(ctx) //nolint:errcheck // The first attempt fails.
		}
		if !slices.Equal(ran, []int{1, 2}) {
			t.Fatal("while the first waited, these ran:", ran)
		}
		endWaits(t, e, db, false)
		if _, err := poll(ctx); err != nil || !slices.Equal(ran, []int{1, 2, 1}) {
			t.Fatal(ran, err)
		}
	})
}

// Whoever reads the error has to find where the hook broke.
func TestEnginesHookPanics(t *testing.T) {
	t.Parallel()
	eachEngine(t, func(t *testing.T, _ engine, db record.DB) {
		ctx := t.Context()
		hook := func(context.Context, record.Tx, *Entry[int], Next) error { panic("no paper") }
		const reports Queue[int] = "reports"
		task, err := Recurring("daily", "@daily", reports, 1, Options{})
		check(t, err)
		scheduler := Scheduler{Static: []Task{task}, Producers: []ScheduledProducer{reports.WithEnqueueHook(hook).Scheduled()}}
		check(t, scheduler.Sync(ctx, db))
		_, err = db.Exec(ctx, database(db, "UPDATE grail_jobs.recurring_tasks SET next_at=statement_timestamp()-interval '1 minute'", "UPDATE grail_jobs_recurring_tasks SET next_at="+sqliteNow+"-60000"))
		check(t, err)
		_, scheduled := scheduler.Tick(ctx, db)

		const done Queue[BatchResult] = "done"
		_, err = StartBatch(ctx, db, BatchOptions{OnFinish: BatchCallback{Queue: done, RequireProducer: true}}, nil)
		check(t, err)
		callbacks, err := BatchCallbacks(db, ForCallbacks(done.WithEnqueueHook(func(context.Context, record.Tx, *Entry[BatchResult], Next) error { panic("no paper") })))
		check(t, err)
		_, finished := callbacks(ctx)

		for name, err := range map[string]error{"job: panic during recurring enqueue: ": scheduled, "job: panic during batch callback enqueue: ": finished} {
			found, ok := errors.AsType[*report.Panic](err)
			if !ok || found.Value != "no paper" || !strings.Contains(string(found.Stack), "policy_engines_test.go") || !strings.Contains(err.Error(), name) {
				t.Errorf("%s got %v", name, err)
			}
		}
	})
}
