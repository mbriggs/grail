package web

import (
	"context"
	"errors"
	"net/http"
	"strconv"
	"time"

	"github.com/mbriggs/grail/internal/errtree"
)

// Counter increments a key without renewing its original expiry, and reads one that
// may not exist yet.
type Counter interface {
	Increment(ctx context.Context, key string, ttl time.Duration) (int64, error)
	ReadCounter(ctx context.Context, key string) (value int64, found bool, err error)
}

// ThrottleError is a request refused for now: past a rate limit, or without a free
// place for its upload. Return it from the action. Failure answers it in plain text
// and JSONErrors in JSON. A Rescue can word it by Scope, and gets a Retry-After if it
// sets none:
//
//	if busy, ok := errors.AsType[*web.ThrottleError](err); ok {
//		return web.RenderText("Slow down.", busy.Status), nil
//	}
type ThrottleError struct {
	// Scope is the RateLimit's, or "uploads" when ReceiveUpload has no place.
	Scope string
	// Status is 429 or 503. Any other is reported as a broken action.
	Status int
	// RetryAfter is how long to wait. It can be longer than needed.
	RetryAfter time.Duration
}

func (e *ThrottleError) Error() string {
	return "web: " + strconv.Quote(e.Scope) + " can't take this request now"
}

// throttled finds a refusal that is the only cause of a failure.
func throttled(err error) *ThrottleError {
	refusal, ok := errors.AsType[*ThrottleError](err)
	if !ok || refusal == nil || !errtree.Single(err, nil) || refusal.Status != http.StatusTooManyRequests && refusal.Status != http.StatusServiceUnavailable {
		return nil
	}
	return refusal
}

// addRetryAfter keeps a Retry-After that the app chose.
func (e *ThrottleError) addRetryAfter(h http.Header) {
	if e.RetryAfter > 0 && h.Get("Retry-After") == "" {
		h.Set("Retry-After", strconv.FormatInt(int64((e.RetryAfter+time.Second-1)/time.Second), 10))
	}
}

func (e *ThrottleError) respond(w http.ResponseWriter) {
	e.addRetryAfter(w.Header())
	message := "Try again later."
	if e.Status == http.StatusServiceUnavailable {
		message = "Uploads busy. Try again."
	}
	http.Error(w, message, e.Status)
}

// Everyone is the key for a limit that all callers share.
const Everyone = "\x00everyone"

// RateLimit allows Max of something in each window. Allow counts every attempt, which
// stops guessing. Check and Record count only work that was accepted.
type RateLimit struct {
	Scope  string
	Max    int64
	Within time.Duration
	// Counter replaces the counter that a call names, such as one in memory for a
	// limit on every request.
	Counter Counter
}

// CounterKey identifies the shared counter for inspection or explicit reset.
// Treat it as sensitive because it contains the subject, such as an email address.
func (l RateLimit) CounterKey(key string) string { return l.Scope + "\x00" + key }

// Allow counts an attempt and reports whether it is within the limit.
func (l RateLimit) Allow(ctx context.Context, c Counter, key string) (bool, error) {
	if l.Within < time.Microsecond {
		return false, errors.New("web: rate limit window must be at least one microsecond")
	}
	if l.Counter != nil {
		c = l.Counter
	}
	n, err := c.Increment(ctx, l.CounterKey(key), l.Within)
	return err == nil && n <= l.Max, err
}

// Attempt is Allow with a ThrottleError past the limit, for an action or a filter that
// has its own counter or key.
func (l RateLimit) Attempt(ctx context.Context, c Counter, key string) error {
	c, err := l.ready(c, key)
	if err != nil {
		return err
	}
	allowed, err := l.Allow(ctx, c, key)
	if err != nil || allowed {
		return err
	}
	return l.refusal()
}

// Check returns a ThrottleError if the limit is used up, and counts nothing. Call
// Record once the work is accepted. Requests that arrive together can all pass, so use
// this to bound cost, and Allow to stop guessing. Use Everyone for one shared count.
// The counter stores a key as it is, so pass a digest of a secret.
func (l RateLimit) Check(ctx context.Context, c Counter, key string) error {
	c, err := l.ready(c, key)
	if err != nil {
		return err
	}
	n, _, err := c.ReadCounter(ctx, l.CounterKey(key))
	if err != nil {
		return err
	}
	if n >= l.Max {
		return l.refusal()
	}
	return nil
}

// Record counts work that passed Check. The work is done by then, so log its error and
// still answer the request.
func (l RateLimit) Record(ctx context.Context, c Counter, key string) error {
	c, err := l.ready(c, key)
	if err != nil {
		return err
	}
	_, err = c.Increment(ctx, l.CounterKey(key), l.Within)
	return err
}

func (l RateLimit) ready(c Counter, key string) (Counter, error) {
	if l.Counter != nil {
		c = l.Counter
	}
	switch {
	case !l.valid():
		return nil, errors.New("web: a limit needs a Scope, a Max and a Within")
	case c == nil:
		return nil, errNoCounter
	case key == "":
		return nil, errors.New("web: a limit needs a key. Use web.Everyone for one count that all callers share")
	}
	return c, nil
}

func (l RateLimit) valid() bool {
	return l.Scope != "" && l.Max >= 1 && l.Within >= time.Microsecond
}

func (l RateLimit) refusal() *ThrottleError {
	return &ThrottleError{Scope: l.Scope, Status: http.StatusTooManyRequests, RetryAfter: l.Within}
}

var errNoCounter = errors.New("web: a limit needs Limits on web.Controller, such as memory.NewCounters(16<<20). A Limits field of your own hides it")

// Limit is a Before filter that counts requests from one RemoteNetwork, using
// Controller.Limits. Past the limit it answers with refuse, or returns a
// ThrottleError if that is nil, which needs the type: Limit[*SessionsController](limit, nil).
// Limits that share a Scope share a count.
//
//	{Before: web.Limit(web.RateLimit{Scope: "sign-in", Max: 10, Within: 3 * time.Minute}, (*SessionsController).tooMany),
//		Only: []string{"Create"}},
//
// It runs where it is listed. A child controller's filters follow its parent's, so
// one there counts only visitors that a parent's sign-in check let through.
func Limit[P controller](limit RateLimit, refuse func(P, context.Context) (Response, error)) func(P, context.Context) (Response, error) {
	return LimitBy(limit, func(c P, _ context.Context) (string, error) {
		if address := RemoteNetwork(c.currentRequest()); address != "" {
			return address, nil
		}
		return "", errors.New("web: can't limit a request without an address. Behind a proxy on a socket, name it with TrustProxies")
	}, refuse)
}

// LimitBy is Limit with a key of your own, such as a user's ID. An empty key isn't
// counted, so visitors without one can't use up each other's attempts. Use
// RateLimit.Allow in the action when the key needs checking first, as an email does.
func LimitBy[P controller](limit RateLimit, key func(P, context.Context) (string, error), refuse func(P, context.Context) (Response, error)) func(P, context.Context) (Response, error) {
	if !limit.valid() || key == nil {
		panic("web: a limit needs a Scope, a Max, a Within and a key")
	}
	return func(c P, ctx context.Context) (Response, error) {
		counter := c.base().Limits
		if counter == nil && limit.Counter == nil {
			return nil, errNoCounter
		}
		subject, err := key(c, ctx)
		if err != nil || subject == "" {
			return nil, err
		}
		allowed, err := limit.Allow(ctx, counter, subject)
		if err != nil || allowed {
			return nil, err
		}
		if refuse != nil {
			response, err := refuse(c, ctx)
			if response == nil && err == nil {
				err = errors.New("web: a limit's refusal needs a response or an error")
			}
			return response, err
		}
		return nil, limit.refusal()
	}
}

func (c *Controller) base() *Controller { return c }
