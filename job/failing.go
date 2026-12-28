package job

import (
	"context"
	"sync"
	"time"

	"github.com/mbriggs/grail/internal/jobrun"
)

// maxBackoff limits how long a worker, scheduler or dispatcher leaves the database alone, and
// so how long each takes to notice that it's back.
const maxBackoff = 5 * time.Second

// source is one Poll of a worker, shared by its goroutines. When it can't be polled, all of
// them leave it alone for Interval, and twice as long after each further failure. Then one
// goroutine tries, and the others follow once it gets through.
type source struct {
	poll     Poll
	interval time.Duration

	mu            sync.Mutex
	probe         *visit // the one poll that is trying now, after a failure
	failures      int    // in a row
	failed, until time.Time
}

// visit is one call of the Poll.
type visit struct {
	started time.Time
	claimed bool
}

// enter returns nil while the source is left alone or another goroutine is trying it.
func (s *source) enter() *visit {
	s.mu.Lock()
	defer s.mu.Unlock()
	now := time.Now()
	if now.Before(s.until) || s.probe != nil {
		return nil
	}
	v := &visit{started: now}
	if s.failures > 0 {
		s.probe = v
	}
	return v
}

// reached lets everyone in again.
func (s *source) reached() { s.probe, s.failures, s.until = nil, 0, time.Time{} }

// claim counts when the visit gets its job. The job can run for hours, so its end says
// nothing about the source.
func (s *source) claim(v *visit) {
	s.mu.Lock()
	defer s.mu.Unlock()
	v.claimed = true
	s.reached()
}

func (s *source) leave(v *visit, worked bool, err error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	job := worked || jobrun.Attempt(err) != nil
	switch {
	case v.claimed:
		return
	case !job && err == nil:
		s.reached()
		return
	case job && err == nil && v.started.After(s.failed):
		s.reached()
		return
	}
	if s.probe == v {
		s.probe = nil
	}
	// Goroutines that were polling together fail together. That is one failure.
	if job || !v.started.After(s.failed) {
		return
	}
	s.failures++
	s.failed = time.Now()
	s.until = s.failed.Add(backoff(s.failures, s.interval))
}

// backoff doubles the interval for each failure after the first.
func backoff(failures int, interval time.Duration) time.Duration {
	limit := max(maxBackoff, interval)
	for range failures - 1 {
		if interval >= limit/2 {
			return limit
		}
		interval *= 2
	}
	return interval
}

// run polls, unless the source is being left alone. That counts as finding nothing.
func (s *source) run(ctx context.Context, wake func()) (worked bool, err error) {
	v := s.enter()
	if v == nil {
		return false, nil
	}
	ctx = context.WithValue(ctx, claimedKey{}, sync.OnceFunc(func() {
		s.claim(v)
		wake()
	}))
	worked, err = runPoll(ctx, s.poll)
	s.leave(v, worked, err)
	return worked, err
}

// retries counts the failures in a row of a scheduler or dispatcher.
type retries int

// wait returns how long to rest after a try.
func (r *retries) wait(failed bool, interval time.Duration) time.Duration {
	if !failed {
		*r = 0
		return interval
	}
	*r++
	return backoff(int(*r), interval)
}

// restart returns how long to wait before starting a process again. One that ran for a while
// starts over. One that ends soon each time, or never gets to run, waits longer and longer.
func (r *retries) restart(ranAWhile bool, delay time.Duration) time.Duration {
	if ranAWhile {
		*r = 0
	}
	return r.wait(true, delay)
}
