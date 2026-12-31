package job

import (
	"context"
	"errors"
	"fmt"
	"runtime/debug"
	"sync"
	"time"

	"github.com/mbriggs/grail/internal/assert"
	"github.com/mbriggs/grail/internal/jobrun"
	"github.com/mbriggs/grail/report"
)

// Poll attempts one job and reports whether it found work. A worker with
// concurrency above one requires a concurrency-safe poller and database pool.
type Poll func(context.Context) (bool, error)

// Worker rotates across queues after each job, including failures.
// Zero values select one goroutine, 100ms idle polls and a 30s shutdown grace.
//
// A queue that can't be polled is left alone for Interval, and then for longer, up to 5
// seconds. If a job's result can't be saved, the goroutine that ran it skips that queue for
// one Interval. The other queues go on.
//
// While there is nothing to do, one goroutine looks for work every Interval, however high
// Concurrency is. A claimed job wakes the next one, so a burst fills them all at once. A
// Poll of your own can't tell the worker that it found something before it returns, so
// there they join one Interval apart.
type Worker struct {
	OnError     func(error)
	Queues      []Poll
	Concurrency int
	Interval    time.Duration
	// Grace is how long active polls get to finish at shutdown, 30 seconds by default.
	Grace time.Duration
}

const defaultGrace = 30 * time.Second

var errWorkerConfiguration = errors.New("job: invalid worker configuration")

// Check validates worker settings without polling.
// A non-nil Poll is opaque. Validate its dependencies when building it.
func (w Worker) Check() error {
	if len(w.Queues) == 0 || w.Concurrency < 0 || w.Interval < 0 || w.Grace < 0 {
		return errWorkerConfiguration
	}
	for _, poll := range w.Queues {
		if poll == nil {
			return errors.New("job: nil queue poller")
		}
	}
	return nil
}

// Drain handles available jobs serially until every queue reports idle.
// It returns on the first error, including context cancellation.
func (w Worker) Drain(ctx context.Context) error {
	if err := w.Check(); err != nil {
		return err
	}
	idle := 0
	for turn := range jobrun.MaxDrainPolls {
		i := turn % len(w.Queues)
		if err := ctx.Err(); err != nil {
			return err
		}
		worked, err := runPoll(ctx, w.Queues[i])
		if err != nil {
			return err
		}
		if worked {
			idle = 0
		} else {
			idle++
			if idle == len(w.Queues) {
				return nil
			}
		}
	}
	return jobrun.ErrWorkLimit
}

var errGraceExpired = jobrun.ErrGraceExpired

type workerPlan struct {
	slots           int
	interval, grace time.Duration
}

func (w Worker) plan() workerPlan {
	if w.Interval == 0 {
		w.Interval = 100 * time.Millisecond
	}
	if w.Grace == 0 {
		w.Grace = defaultGrace
	}
	w.Concurrency = max(w.Concurrency, 1)
	plan := workerPlan{slots: w.Concurrency, interval: w.Interval, grace: w.Grace}
	plan.check()
	return plan
}
func (p workerPlan) check() {
	assert.That(p.slots > 0 && p.interval > 0 && p.grace > 0, "job: invalid normalized worker")
}

// Run stops accepting work on cancellation. It lets active polls finish
// during Grace, then cancels their contexts and waits for them to return.
// Pollers must honor context cancellation. OnError may run concurrently.
func (w Worker) Run(ctx context.Context) error {
	if err := w.Check(); err != nil {
		return err
	}
	plan := w.plan()
	w.Concurrency, w.Interval, w.Grace = plan.slots, plan.interval, plan.grace
	w.OnError = errorHandler("worker", w.OnError)
	ctx, stop := context.WithCancel(ctx)
	defer stop()
	work, cancel := context.WithCancelCause(context.WithoutCancel(ctx))
	work = context.WithValue(work, stoppingKey{}, ctx.Done())
	defer cancel(nil)
	idlers := newIdlers(w.Interval)
	queues := make([]*source, len(w.Queues))
	for i, poll := range w.Queues {
		queues[i] = &source{poll: poll, interval: w.Interval}
	}
	var group sync.WaitGroup
	failures := make([]error, w.Concurrency)
	for i := range failures {
		group.Go(func() {
			defer func() {
				if v := recover(); v != nil {
					assert.Rethrow(v)
					failures[i] = fmt.Errorf("job poller panic: %w", &report.Panic{Value: v, Stack: debug.Stack()})
					stop()
				}
			}()
			w.work(ctx, work, queues, i%len(queues), idlers)
		})
	}
	<-ctx.Done()
	timer := time.AfterFunc(w.Grace, func() { cancel(errGraceExpired) })
	defer timer.Stop()
	group.Wait()
	return errors.Join(failures...)
}

// work polls the queues in turn until ctx ends. Its jobs run with the context work.
func (w Worker) work(ctx, work context.Context, queues []*source, next int, idlers *idlers) {
	idle, looking := 0, true
	// A job whose result was refused is there again at once, often first in line. Only the
	// goroutine that ran it waits, since other jobs in the queue may be fine.
	skip := make([]time.Time, len(queues))
	var rest time.Time
	for ; ctx.Err() == nil; next = (next + 1) % len(queues) {
		wake := func() {}
		if looking && w.Concurrency > 1 {
			wake = idlers.wake
		}
		var worked bool
		var err error
		if !time.Now().Before(skip[next]) {
			worked, err = queues[next].run(work, wake)
		}
		if err != nil {
			w.OnError(reported(work, err))
			if !recordedFailure(err) {
				rest = time.Now().Add(w.Interval)
				skip[next] = rest
			}
		}
		if worked && (err == nil || recordedFailure(err)) {
			// The first job woke the next goroutine, and so on until one found
			// nothing. Waking them for each later job would only add polls.
			idle, looking = 0, false
			continue
		}
		idle++
		if idle < len(queues) {
			continue
		}
		// Don't take the turn while skipping a queue, or nobody looks at that one.
		if wait := time.Until(rest); wait > 0 {
			sleep(ctx, wait)
		} else {
			idlers.wait(ctx)
		}
		idle, looking = 0, true
	}
}

func sleep(ctx context.Context, d time.Duration) {
	select {
	case <-ctx.Done():
	case <-time.After(d):
	}
}

// idlers are the goroutines of a worker that found nothing. One at a time waits for the
// interval, and the others wait for a job or for their turn.
type idlers struct {
	turn, found chan struct{}
	interval    time.Duration
	// due is the next look. Only the goroutine whose turn it is may use it. It stays
	// when that one is woken early, so that jobs in other queues don't wait longer.
	due time.Time
}

func newIdlers(interval time.Duration) *idlers {
	return &idlers{turn: make(chan struct{}, 1), found: make(chan struct{}, 1), interval: interval}
}

// wait returns when it's time to look again, or once the worker stops. The turn ends
// before the caller looks, since a poll runs the job that it finds and can take hours.
func (i *idlers) wait(ctx context.Context) {
	select {
	case <-ctx.Done():
		return
	case <-i.found:
		return
	case i.turn <- struct{}{}:
	}
	defer func() { <-i.turn }()
	if now := time.Now(); !i.due.After(now) {
		i.due = now.Add(i.interval)
	}
	select {
	case <-ctx.Done():
	case <-i.found:
	case <-time.After(time.Until(i.due)):
	}
}

// wake has one idle goroutine look now. If none is idle, the next one looks once more.
func (i *idlers) wake() {
	select {
	case i.found <- struct{}{}:
	default:
	}
}

// claimedKey holds the worker's func() for a poll that found a job.
type claimedKey struct{}

// claimed tells the worker about a job before it runs, since there may be more. The job
// gets the returned context, so that what it polls itself doesn't wake the worker.
func claimed(ctx context.Context) context.Context {
	// The job may run for long, and its own operations have no service that reports them.
	if line := held(ctx); line != nil {
		line.release(nil)
		ctx = context.WithValue(ctx, heldKey{}, (*heldLine)(nil))
	}
	wake, _ := ctx.Value(claimedKey{}).(func())
	if wake == nil {
		return ctx
	}
	wake()
	return context.WithValue(ctx, claimedKey{}, (func())(nil))
}

// A retry or a parked job made progress. An interrupted acknowledgement
// or an independent poll error still needs the idle delay to avoid spinning.
func recordedFailure(err error) bool {
	attempt := jobrun.Attempt(err)
	return attempt != nil && attempt.Recorded
}

// MaintenancePoll runs one page per poll, starting immediately and then at
// most once a minute. Return the number processed and whether another page
// is due on the next rotation. An error ends this sweep. Concurrent calls
// to the same poll skip a busy sweep. Separate processes run independently.
func MaintenancePoll(sweep func(context.Context) (count int64, more bool, err error)) Poll {
	if sweep == nil {
		return nil
	}
	var mu sync.Mutex
	var next time.Time
	var paging bool
	return func(ctx context.Context) (bool, error) {
		// A sweep can outlast its interval. Other workers must be able
		// to move on to ordinary jobs without starting a competing sweep.
		if !mu.TryLock() {
			return false, nil
		}
		defer mu.Unlock()
		if !paging {
			now := time.Now()
			if now.Before(next) {
				return false, nil
			}
			next = now.Add(time.Minute)
		}
		// Yield to the other queues after each page. Keep Drain running
		// even if this page only attempted callbacks that failed.
		paging = false
		inner := claimed(ctx)
		if line := held(ctx); line != nil {
			inner = context.WithValue(inner, heldKey{}, line) // A sweep isn't a job.
		}
		n, more, err := sweep(inner)
		paging = more && err == nil
		return n > 0 || paging, err
	}
}

// ErrClaimLost means another worker may now own the job.
var ErrClaimLost = jobrun.ErrClaimLost
