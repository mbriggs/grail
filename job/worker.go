package job

import (
	"context"
	"errors"
	"fmt"
	"runtime/debug"
	"sync"
	"time"
)

// Poll attempts one job and reports whether it found work. A worker with
// concurrency above one requires a concurrency-safe poller and database pool.
type Poll func(context.Context) (bool, error)

// Worker rotates across queues after each job, including failures.
// Zero values select one goroutine, 100ms idle polls and a 30s shutdown grace.
type Worker struct {
	Queues      []Poll
	Concurrency int
	Interval    time.Duration
	Grace       time.Duration
	OnError     func(error)
	Lifecycle   Lifecycle
}

func (w Worker) validate() error {
	if len(w.Queues) == 0 || w.Concurrency < 0 || w.Interval < 0 || w.Grace < 0 {
		return errors.New("job: invalid worker configuration")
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
	if err := w.validate(); err != nil {
		return err
	}
	life := w.Lifecycle.start(ctx, ProcessInfo{Kind: "worker", Concurrency: 1}, errorHandler("worker", w.OnError))
	defer life.exit(ctx)
	defer life.stop(ctx)
	idle := 0
	for i := 0; idle < len(w.Queues); i = (i + 1) % len(w.Queues) {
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
		}
	}
	return nil
}

var errGraceExpired = errors.New("job: worker grace expired")

// Run stops accepting work on cancellation. It lets active polls finish
// during Grace, then cancels their contexts and waits for them to return.
// Pollers must honor context cancellation. OnError may run concurrently.
func (w Worker) Run(ctx context.Context) error {
	if err := w.validate(); err != nil {
		return err
	}
	if w.Interval == 0 {
		w.Interval = 100 * time.Millisecond
	}
	if w.Grace == 0 {
		w.Grace = 30 * time.Second
	}
	w.OnError = errorHandler("worker", w.OnError)
	life := w.Lifecycle.start(ctx, ProcessInfo{Kind: "worker", Concurrency: w.Concurrency}, w.OnError)
	defer life.exit(ctx)
	parent := ctx
	ctx, stop := context.WithCancelCause(ctx)
	defer stop(nil)
	work, cancel := context.WithCancelCause(context.WithoutCancel(ctx))
	work = context.WithValue(work, stoppingKey{}, ctx.Done())
	defer cancel(nil)
	var group sync.WaitGroup
	for i := range max(w.Concurrency, 1) {
		group.Go(func() {
			defer func() {
				if v := recover(); v != nil {
					stop(fmt.Errorf("job poller panic: %v\n%s", v, debug.Stack()))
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
	if parent.Err() == nil {
		return context.Cause(ctx)
	}
	return nil
}

// A retry or a parked job made progress. An interrupted acknowledgement
// or an independent poll error still needs the idle delay to avoid spinning.
func recordedFailure(err error) bool {
	return singleCause(err, func(e error) bool {
		attempt, ok := e.(*attemptError)
		return ok && attempt.recorded
	})
}

func maintenancePoll(sweep func(context.Context) (int64, error)) Poll {
	var mu sync.Mutex
	var next time.Time
	return func(ctx context.Context) (bool, error) {
		mu.Lock()
		if time.Now().Before(next) {
			mu.Unlock()
			return false, nil
		}
		next = time.Now().Add(time.Minute)
		mu.Unlock()
		n, err := sweep(ctx)
		return n > 0, err
	}
}
