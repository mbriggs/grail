package web

import (
	"context"
	"errors"
	"net/http"
	"strconv"
	"time"
)

// Counter increments a key without renewing its original expiry.
type Counter interface {
	Increment(context.Context, string, time.Duration) (int64, error)
}

type RateLimit struct {
	Scope  string
	Max    int64
	Within time.Duration
}

// CounterKey identifies the shared counter for inspection or explicit reset.
// Treat it as sensitive because it contains the subject, such as an email address.
func (l RateLimit) CounterKey(key string) string { return l.Scope + "\x00" + key }

func (l RateLimit) Allow(ctx context.Context, c Counter, key string) (bool, error) {
	if l.Within < time.Microsecond {
		return false, errors.New("web: rate limit window must be at least one microsecond")
	}
	n, err := c.Increment(ctx, l.CounterKey(key), l.Within)
	return err == nil && n <= l.Max, err
}

// Limit is a Before filter that counts requests from one address, using
// Controller.Limits. Past the limit it answers with refuse, or a plain 429 if that is
// nil. Limits that share a Scope share a count.
//
//	{Before: web.Limit(web.RateLimit{Scope: "sign-in", Max: 10, Within: 3 * time.Minute}, (*SessionsController).tooMany),
//		Only: []string{"Create"}},
//
// It runs where it is listed. A child controller's filters follow its parent's, so
// one there counts only visitors that a parent's sign-in check let through.
func Limit[P controller](limit RateLimit, refuse func(P, context.Context) (Response, error)) func(P, context.Context) (Response, error) {
	return LimitBy(limit, func(c P, _ context.Context) (string, error) {
		if address := RemoteIP(c.currentRequest()); address != "" {
			return address, nil
		}
		return "", errors.New("web: can't limit a request without an address. Behind a proxy on a socket, name it with TrustProxies")
	}, refuse)
}

// LimitBy is Limit with a key of your own, such as a user's ID. An empty key isn't
// counted, so visitors without one can't use up each other's attempts. Use
// RateLimit.Allow in the action when the key needs checking first, as an email does.
func LimitBy[P controller](limit RateLimit, key func(P, context.Context) (string, error), refuse func(P, context.Context) (Response, error)) func(P, context.Context) (Response, error) {
	if limit.Scope == "" || limit.Max < 1 || limit.Within < time.Microsecond || key == nil {
		panic("web: a limit needs a Scope, a Max, a Within and a key")
	}
	return func(c P, ctx context.Context) (Response, error) {
		counter := c.counter()
		if counter == nil {
			return nil, errors.New("web: a limit needs Limits on web.Controller, such as memory.NewCounters(1<<20). A Limits field of your own hides it")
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
		return func(w http.ResponseWriter) error {
			w.Header().Set("Retry-After", strconv.FormatInt(int64((limit.Within+time.Second-1)/time.Second), 10))
			return RenderText("Try again later.\n", http.StatusTooManyRequests)(w)
		}, nil
	}
}

func (c *Controller) counter() Counter { return c.Limits }
