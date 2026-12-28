package job

import (
	"context"
	"slices"
	"sync"
	"time"

	"github.com/mbriggs/grail/internal/errtree"
)

// heldLine keeps back the log line of a failed operation until the service that ran it knows
// whether another line has the same error. A custom Poll may handle an error itself, and
// then the operation's own line is the only one.
//
// It holds just the last failure. Two operations can fail with the same error value, and a
// service returns the last one.
type heldLine struct {
	claimErr error // The last failed claim, whose queue a Poll returns without.
	claimed  string
	logged   error // The report that WithLogging wrote a line for.
	last     *line
	mu       sync.Mutex
}

type line struct {
	err   error
	write func(elsewhere bool)
	timer *time.Timer
	once  sync.Once
}

// flush writes the line once. A second caller waits until it's written.
func (l *line) flush(elsewhere bool) {
	l.once.Do(func() { l.write(elsewhere) })
}

// maxHold is how long a line can wait for its service, which normally has the error at once.
const maxHold = time.Second

type heldKey struct{}

func hold(ctx context.Context) (context.Context, *heldLine) {
	h := new(heldLine)
	return context.WithValue(ctx, heldKey{}, h), h
}

func held(ctx context.Context) *heldLine {
	h, _ := ctx.Value(heldKey{}).(*heldLine)
	return h
}

func (h *heldLine) claimFailed(e Event) {
	h.mu.Lock()
	defer h.mu.Unlock()
	h.claimErr, h.claimed = e.Err, e.Queue
}

// queue names the queue whose failed claim caused err, if one did.
func (h *heldLine) queue(err error) string {
	h.mu.Lock()
	defer h.mu.Unlock()
	if h.claimErr == nil || !contains(err, h.claimErr) {
		return ""
	}
	return h.claimed
}

// keep holds a line, which must not panic, and writes the one before it.
func (h *heldLine) keep(err error, write func(elsewhere bool)) {
	l := &line{err: err, write: write}
	l.timer = time.AfterFunc(maxHold, func() { l.flush(false) })
	h.replace(l, nil)
}

// release writes the line. If its error is in sent, another line has it already.
func (h *heldLine) release(sent error) { h.replace(nil, sent) }

func (h *heldLine) replace(next *line, sent error) {
	h.mu.Lock()
	l := h.last
	h.last = next
	h.mu.Unlock()
	if l != nil {
		l.timer.Stop()
		l.flush(sent != nil && contains(sent, l.err))
	}
}

func (h *heldLine) reportLogged(err error) {
	h.mu.Lock()
	defer h.mu.Unlock()
	h.logged = err
}

func (h *heldLine) loggedReport() error {
	h.mu.Lock()
	defer h.mu.Unlock()
	return h.logged
}

// contains looks for the error itself, and also ends for a wrapper that holds itself. Errors
// that aren't pointers have no identity inside another one, and so may be logged twice.
func contains(err, target error) bool {
	found, _ := errtree.Identities(err)
	return errtree.Exact(err, target) || slices.Contains(found, target)
}

// serve runs one operation of a service. It passes a failure to failed, which reports it,
// unless the service is stopping.
// A limit of zero is none.
func serve(ctx context.Context, limit time.Duration, operation func(context.Context) error, failed func(error)) error {
	var sent error
	inner, line := hold(ctx)
	defer func() { line.release(sent) }()
	var err error
	if limit > 0 {
		err = limitCall(inner, limit, operation)
	} else {
		err = operation(inner)
	}
	if err != nil && ctx.Err() == nil {
		failed(err)
		sent = err
	} else if canceled(ctx, err) {
		sent = err // Stopping isn't worth a line.
	}
	return err
}
