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
)

// Poll attempts one job and reports whether it found work. A worker with
// concurrency above one requires a concurrency-safe poller and database pool.
type Poll func(context.Context) (bool, error)

// Worker rotates across queues after each job, including failures.
// Zero values select one goroutine, 100ms idle polls and a 30s shutdown grace.
type Worker struct {
	OnError     func(error)
	Lifecycle   Lifecycle
	Queues      []Poll
	Concurrency int
	Interval    time.Duration
	Grace       time.Duration
}

var ErrWorkerConfiguration = errors.New("job: invalid worker configuration")

// Check validates worker settings without calling polls or lifecycle hooks.
// A non-nil Poll is opaque. Validate its dependencies when building it.
func (w Worker) Check() error {
	if len(w.Queues) == 0 || w.Concurrency < 0 || w.Interval < 0 || w.Grace < 0 {
		return ErrWorkerConfiguration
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
	life := w.Lifecycle.start(ctx, ProcessInfo{Kind: "worker", Concurrency: 1}, errorHandler("worker", w.OnError))
	defer life.exit(ctx)
	defer life.stop(ctx)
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
		w.Grace = 30 * time.Second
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
	life := w.Lifecycle.start(ctx, ProcessInfo{Kind: "worker", Concurrency: w.Concurrency}, w.OnError)
	defer life.exit(ctx)
	ctx, stop := context.WithCancel(ctx)
	defer stop()
	work, cancel := context.WithCancelCause(context.WithoutCancel(ctx))
	work = context.WithValue(work, stoppingKey{}, ctx.Done())
	defer cancel(nil)
	var group sync.WaitGroup
	failures := make([]error, w.Concurrency)
	for i := range failures {
		group.Go(func() {
			defer func() {
				if v := recover(); v != nil {
					assert.Rethrow(v)
					failures[i] = fmt.Errorf("job poller panic: %v\n%s", v, debug.Stack())
					stop()
				}
			}()
			idle := 0
			for next := i % len(w.Queues); ctx.Err() == nil; next = (next + 1) % len(w.Queues) {
				worked, err := runPoll(work, w.Queues[next])
				if err != nil {
					w.OnError(err)
				}
				if worked && (err == nil || recordedFailure(err)) {
					idle = 0
					continue
				}
				idle++
				if idle < len(w.Queues) {
					continue
				}
				select {
				case <-ctx.Done():
					return
				case <-time.After(w.Interval):
					idle = 0
				}
			}
		})
	}
	<-ctx.Done()
	timer := time.AfterFunc(w.Grace, func() { cancel(errGraceExpired) })
	defer timer.Stop()
	life.stop(ctx)
	group.Wait()
	return errors.Join(failures...)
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
		n, more, err := sweep(ctx)
		paging = more && err == nil
		return n > 0 || paging, err
	}
}

// ErrClaimLost means another worker may now own the job.
var ErrClaimLost = jobrun.ErrClaimLost
