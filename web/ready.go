package web

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"
	"sync"
	"time"
)

const (
	// readyTimeout is less than load balancers usually wait for an answer.
	readyTimeout = 2 * time.Second
	// readyFor is how long an answer counts. Anyone can ask, and each check costs a query.
	readyFor = time.Second
	// readyReports is how often an outage is reported while it lasts.
	readyReports = time.Minute
)

var errReadyTimeout = errors.New("web: the Ready check took too long")

// readiness answers /ready. All requests share one check at a time.
type readiness struct {
	check   func(context.Context) error
	release string

	mu       sync.Mutex
	running  chan struct{} // Closed when the check ends, nil if none runs.
	deadline time.Time     // For the check that runs, and everyone who waits for it.
	failure  error
	checked  time.Time
	reported time.Time
}

// handler serves GET and HEAD /ready before next.
func (c *readiness) handler(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodGet && r.Method != http.MethodHead || r.URL.EscapedPath() != "/ready" {
			next.ServeHTTP(w, r)
			return
		}
		err := c.ask(r.Context())
		if r.Context().Err() != nil {
			return // Nobody waits for the answer.
		}
		status, text := http.StatusOK, "ready"
		if c.release != "" {
			text += " " + c.release
		}
		if err != nil {
			// The cause may name hosts and users. It goes to the reports.
			status, text = http.StatusServiceUnavailable, "unavailable"
			if c.reportDue() {
				reportRequest(r, nil, err)
			}
		}
		w.Header().Set("Content-Type", "text/plain; charset=utf-8")
		w.Header().Set("Cache-Control", "no-store")
		w.WriteHeader(status)
		if r.Method != http.MethodHead {
			_, _ = io.WriteString(w, text) // The client may have gone.
		}
	})
}

// ask returns a recent result, or waits for the check that finds one.
func (c *readiness) ask(ctx context.Context) error {
	c.mu.Lock()
	if c.running == nil && time.Since(c.checked) < readyFor {
		defer c.mu.Unlock()
		return c.failure
	}
	if c.running == nil {
		c.running, c.deadline = make(chan struct{}), time.Now().Add(readyTimeout)
		// Others may wait for this check after the request that started it is gone.
		go c.run(context.WithoutCancel(ctx), c.deadline)
	}
	running, left := c.running, time.Until(c.deadline)
	c.mu.Unlock()
	timer := time.NewTimer(left)
	defer timer.Stop()
	select {
	case <-running:
		c.mu.Lock()
		defer c.mu.Unlock()
		return c.failure
	case <-ctx.Done():
		return ctx.Err()
	case <-timer.C:
		// A check that ignores its deadline keeps its place, so that they can't pile up.
		return errReadyTimeout
	}
}

func (c *readiness) run(ctx context.Context, deadline time.Time) {
	ctx, cancel := context.WithDeadline(ctx, deadline)
	defer cancel()
	failure := c.call(ctx)
	if failure == nil && !time.Now().Before(deadline) {
		failure = errReadyTimeout // It may no longer be true.
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	c.failure, c.checked = failure, time.Now()
	close(c.running)
	c.running = nil
}

func (c *readiness) reportDue() bool {
	c.mu.Lock()
	defer c.mu.Unlock()
	if !c.reported.IsZero() && time.Since(c.reported) < readyReports {
		return false
	}
	c.reported = time.Now()
	return true
}

// call turns a panic into an error, since nothing above this goroutine would catch it.
func (c *readiness) call(ctx context.Context) (failure error) {
	defer func() {
		if v := recover(); v != nil {
			failure = fmt.Errorf("web: the Ready check panicked: %v", v)
		}
	}()
	return c.check(ctx)
}
