package job

import (
	"context"
	"errors"
	"log/slog"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"testing/synctest"
	"time"

	"github.com/mbriggs/grail/internal/jobrun"
	"github.com/mbriggs/grail/record"
	"github.com/mbriggs/grail/report"
)

var errDown = errors.New("connection refused")

func TestBackoff(t *testing.T) {
	t.Parallel()
	for _, test := range []struct {
		interval time.Duration
		want     []time.Duration
	}{
		{100 * time.Millisecond, []time.Duration{100e6, 200e6, 400e6, 800e6, 1600e6, 3200e6, 5e9, 5e9}},
		{time.Minute, []time.Duration{time.Minute, time.Minute}},
	} {
		for i, want := range test.want {
			if got := backoff(i+1, test.interval); got != want {
				t.Errorf("%v, failure %d: %v, want %v", test.interval, i+1, got, want)
			}
		}
	}
	if got := backoff(1<<30, 1); got != maxBackoff {
		t.Error("after very many failures", got)
	}
}

// One goroutine tries an unreachable database, at growing intervals. All of them work
// again as soon as it's back, and a second outage starts over.
func TestOutage(t *testing.T) {
	t.Parallel()
	synctest.Test(t, func(t *testing.T) {
		var mu sync.Mutex
		var tries []time.Duration
		var down atomic.Bool
		var jobs atomic.Int32
		start := time.Now()
		began := make(chan time.Time, 100)
		poll := func(ctx context.Context) (bool, error) {
			if down.Load() {
				mu.Lock()
				defer mu.Unlock()
				tries = append(tries, time.Since(start))
				return false, errDown
			}
			if jobs.Add(-1) < 0 {
				jobs.Add(1)
				return false, nil
			}
			claimed(ctx)
			began <- time.Now()
			time.Sleep(time.Hour)
			return true, nil
		}
		w := Worker{Queues: []Poll{poll}, Concurrency: 7, Interval: 100 * time.Millisecond, Grace: 2 * time.Hour, OnError: func(error) {}}
		outage := func(length time.Duration) []time.Duration {
			start, tries = time.Now(), nil
			down.Store(true)
			time.Sleep(length)
			synctest.Wait()
			down.Store(false)
			return tries
		}
		while(t, w, func() {
			time.Sleep(time.Second + time.Millisecond)
			first := outage(45 * time.Second)
			if len(first) != 14 {
				t.Errorf("%d tries in 45 seconds: %v", len(first), first)
			}
			for i := 1; i < len(first); i++ {
				if gap := first[i] - first[i-1]; gap > maxBackoff+w.Interval || i > 1 && gap < first[i-1]-first[i-2] {
					t.Errorf("the waits don't grow up to %v: %v", maxBackoff, first)
				}
			}
			time.Sleep(6 * time.Second)
			if second := outage(time.Second); len(second) != 4 {
				t.Errorf("a second outage starts with short waits: %v", second)
			}
			back := time.Now()
			jobs.Store(7)
			seen := make([]time.Duration, 7)
			for i := range seen {
				seen[i] = (<-began).Sub(back)
			}
			if seen[0] != seen[6] || seen[6] > time.Second {
				t.Errorf("the goroutines went back to work after %v", seen)
			}
		})
	})
}

// A database that doesn't answer holds up one goroutine and not all of them.
func TestOneGoroutineTriesAHangingDatabase(t *testing.T) {
	t.Parallel()
	synctest.Test(t, func(t *testing.T) {
		var tries, trying, most atomic.Int32
		hanging := func(context.Context) (bool, error) {
			tries.Add(1)
			now := trying.Add(1)
			for old := most.Load(); now > old && !most.CompareAndSwap(old, now); old = most.Load() {
			}
			defer trying.Add(-1)
			time.Sleep(3 * time.Second)
			return false, errDown
		}
		while(t, Worker{Queues: []Poll{hanging}, Concurrency: 7, Interval: 100 * time.Millisecond, OnError: func(error) {}}, func() {
			time.Sleep(3*time.Second + time.Millisecond)
			synctest.Wait()
			most.Store(0)
			tries.Store(0)
			time.Sleep(time.Minute)
			if most.Load() != 1 || tries.Load() < 8 {
				t.Errorf("%d goroutines tried together, %d times in all", most.Load(), tries.Load())
			}
		})
	})
}

// A long job says nothing about the database when it ends, and an old answer still does.
func TestOverlappingVisits(t *testing.T) {
	t.Parallel()
	synctest.Test(t, func(t *testing.T) {
		s := &source{interval: 100 * time.Millisecond}
		fail := func() {
			t.Helper()
			time.Sleep(time.Until(s.until))
			v := s.enter()
			if v == nil {
				t.Fatal("nobody may try after the wait")
			}
			time.Sleep(time.Millisecond)
			s.leave(v, false, errDown)
		}
		time.Sleep(time.Millisecond)
		early := s.enter()
		time.Sleep(time.Millisecond)
		fail()
		time.Sleep(time.Until(s.until))
		long := s.enter() // It tries, and finds a job.
		s.claim(long)
		time.Sleep(time.Millisecond)
		fail()
		time.Sleep(time.Until(s.until))
		probe := s.enter()
		for _, end := range []error{nil, &jobrun.AttemptError{}, errDown} {
			s.leave(long, end == nil, end)
			if s.probe != probe || s.failures != 1 || s.enter() != nil {
				t.Errorf("a job from before the outage ended with %v and let the others in", end)
			}
		}
		// A poll of the app's own that doesn't tell when it got its job.
		s.leave(early, true, nil)
		if s.probe != probe || s.failures != 1 {
			t.Error("a poll from before the outage let the others in")
		}
		s.leave(probe, false, errDown)
		fail()
		if s.failures != 3 || s.enter() != nil {
			t.Fatal("failures", s.failures)
		}
		s.leave(early, false, nil)
		if s.failures != 0 || s.enter() == nil || s.enter() == nil {
			t.Error("the database has answered, and the others still wait")
		}
	})
}

// Both engines say whether a retry was reported.
func TestRetrySaysIfItWasReported(t *testing.T) {
	t.Parallel()
	eachEngine(t, func(t *testing.T, _ engine, db record.DB) {
		for _, want := range []bool{false, true} {
			got := 0
			ctx := report.WithSubscriber(t.Context(), "test", func(context.Context, report.Event) { got++ })
			runner := Runner[string]{Queue: lanes, Rules: []Rule[string]{{Name: "again", Match: func(error) bool { return true }, Attempts: 5, Report: want, Wait: Fixed(time.Hour, 0)}}}
			poll, err := runner.Handle(func(context.Context, int64, string) error { return errDown }).Poll(db)
			check(t, err)
			check(t, lanes.Submit(ctx, db, "x"))
			_, err = poll(ctx)
			attempt := jobrun.Attempt(err)
			if attempt == nil || !attempt.Recorded || attempt.Sent != want || got != map[bool]int{true: 1}[want] {
				t.Errorf("report %v: %+v, %d reports", want, attempt, got)
			}
		}
	})
}

// A failing queue is left alone while a busy one beside it goes on.
func TestFailingQueueBesideBusyOne(t *testing.T) {
	t.Parallel()
	refused := &jobrun.AttemptError{}
	for name, test := range map[string]struct {
		cause  error
		claims bool
		slots  int
		most   int32
	}{
		// After 0, 0.1, 0.3, 0.7, 1.5, 3.1 and 6.3 seconds. At first two may try together.
		"unreachable, one goroutine":    {errDown, false, 1, 7},
		"unreachable, seven":            {errDown, false, 7, 7 + 6},
		"refused commit, one goroutine": {refused, true, 1, 100},
		"refused commit, seven":         {refused, true, 7, 700},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			synctest.Test(t, func(t *testing.T) {
				var failures, done atomic.Int32
				failing := func(ctx context.Context) (bool, error) {
					if test.claims {
						claimed(ctx)
					}
					failures.Add(1)
					return false, test.cause
				}
				busy := func(ctx context.Context) (bool, error) {
					claimed(ctx)
					time.Sleep(10 * time.Millisecond)
					done.Add(1)
					return true, nil
				}
				while(t, Worker{Queues: []Poll{failing, busy}, Concurrency: test.slots, Interval: 100 * time.Millisecond, OnError: func(error) {}}, func() {
					time.Sleep(10*time.Second - time.Microsecond)
					if failed := failures.Load(); failed < test.most/2 || failed > test.most || int(done.Load()) < test.slots*980 {
						t.Errorf("%d failures beside %d jobs, want at most %d", failed, done.Load(), test.most)
					}
				})
			})
		})
	}
}

// One job whose result is always refused, first in line each time, can keep three goroutines
// busy here: one runs it for 50ms while two sit out their 100ms. The others are free.
func TestJobThatCannotBeSaved(t *testing.T) {
	t.Parallel()
	synctest.Test(t, func(t *testing.T) {
		var taken atomic.Bool
		var failures, jobs atomic.Int32
		poll := func(ctx context.Context) (bool, error) {
			if taken.CompareAndSwap(false, true) {
				claimed(ctx)
				time.Sleep(50 * time.Millisecond)
				taken.Store(false)
				failures.Add(1)
				return false, &jobrun.AttemptError{}
			}
			if jobs.Add(-1) < 0 {
				jobs.Add(1)
				return false, nil
			}
			claimed(ctx)
			time.Sleep(time.Millisecond)
			return true, nil
		}
		while(t, Worker{Queues: []Poll{poll}, Concurrency: 5, Interval: 100 * time.Millisecond, OnError: func(error) {}}, func() {
			time.Sleep(time.Second)
			jobs.Store(200)
			time.Sleep(time.Second)
			synctest.Wait() // A poll that finds nothing takes one off for a moment.
			if left := jobs.Load(); left != 0 {
				t.Errorf("%d of 200 jobs are still waiting after a second", left)
			}
			if got := failures.Load(); got > 40 {
				t.Errorf("%d tries in 2 seconds", got)
			}
		})
	})
}

// Each failure is logged once: by the report subscriber, or in short without one.
func TestFailureIsLoggedOnce(t *testing.T) { //nolint:paralleltest // It replaces the default logger.
	var logs strings.Builder
	previous := slog.Default()
	slog.SetDefault(slog.New(slog.NewTextHandler(&logs, nil)))
	defer slog.SetDefault(previous)
	var sent []error
	watched := report.WithSubscriber(t.Context(), "test", func(_ context.Context, e report.Event) { sent = append(sent, e.Err) })
	stopped, cancel := context.WithCancel(watched)
	cancel()
	for name, test := range map[string]struct {
		ctx            context.Context //nolint:containedctx // Each case has its own.
		err            error
		reports, lines int
	}{
		"no subscriber":          {t.Context(), errDown, 0, 1},
		"subscriber":             {watched, errDown, 1, 0},
		"retry without a report": {watched, jobrun.Finish(watched, errDown, nil, false, false), 0, 1},
		"retry with a report":    {watched, jobrun.Finish(watched, errDown, nil, false, true), 0, 0}, // sent by the engine
		"parked job":             {watched, jobrun.Finish(watched, errDown, nil, true, false), 0, 0},
		"reported to nobody":     {watched, jobrun.Finish(t.Context(), errDown, nil, true, false), 0, 1},
		"reported by the poll":   {t.Context(), jobrun.Finish(watched, errDown, nil, true, false), 0, 0},
		"end of the grace":       {stopped, context.Canceled, 0, 1},
	} {
		logs.Reset()
		sent = nil
		_, err := runPoll(test.ctx, func(context.Context) (bool, error) { return false, test.err })
		if len(sent) != test.reports {
			t.Errorf("%s: %d reports, want %d", name, len(sent), test.reports)
		}
		errorHandler("worker", nil)(reported(test.ctx, err))
		if got := strings.Count(logs.String(), "job worker"); got != test.lines {
			t.Errorf("%s: %d lines, want %d: %s", name, got, test.lines, logs.String())
		}
		var own []error
		errorHandler("worker", func(err error) { own = append(own, err) })(reported(test.ctx, test.err))
		if !slices.Equal(own, []error{test.err}) {
			t.Errorf("%s: the app's own handler got %v", name, own)
		}
	}
	logs.Reset()
	sent = nil
	polls := 0
	ctx, stop := context.WithCancel(watched)
	check(t, Worker{Interval: time.Millisecond, Queues: []Poll{func(context.Context) (bool, error) {
		if polls++; polls == 3 {
			stop()
		}
		return false, errDown
	}}}.Run(ctx))
	if len(sent) != 3 || strings.Contains(logs.String(), "job worker") {
		t.Errorf("%d reports for 3 failures, and %q", len(sent), logs.String())
	}
}
