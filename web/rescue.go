package web

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"reflect"
	"slices"

	"github.com/mbriggs/grail/internal/errtree"
)

var errRescueResponse = errors.New("web: a Rescue must return a response or the error it was given")

// splitRescues takes the Rescue callbacks out of a chain, latest first, so that a
// child controller answers before its parent.
func splitRescues[P any](chain []Filter[P]) (rescues, rest []Filter[P]) {
	for _, f := range chain {
		if f.Rescue != nil {
			rescues = append([]Filter[P]{f}, rescues...)
		} else {
			rest = append(rest, f)
		}
	}
	return rescues, rest
}

// rescued runs an action with all its other filters inside, so an Around has
// already rolled back before a Rescue sees the failure. An action that succeeded, or
// a Before that answered, may have saved something, so a later failure is not a
// refusal to explain.
func rescued[P any](rescues, chain []Filter[P], action controllerAction[P]) controllerAction[P] {
	return func(c P, ctx context.Context) (Response, error) {
		return func(w http.ResponseWriter) error {
			out, ok := w.(*buffer)
			owner, bound := any(c).(controller)
			if !ok || !bound {
				return errors.New("web: a Rescue needs a dispatched controller")
			}
			restore := owner.checkpoint(out)
			answered := false
			watched := slices.Clone(chain)
			for i, f := range watched {
				if f.Before != nil {
					watched[i].Before = func(c P, ctx context.Context) (Response, error) {
						response, err := f.Before(c, ctx)
						answered = answered || err == nil && response != nil
						return response, err
					}
				}
			}
			response, err := filtered(watched, func(c P, ctx context.Context) (Response, error) {
				response, err := action(c, ctx)
				answered = err == nil // Even with no response, which is a mistake to report.
				return response, err
			})(c, ctx)
			if err == nil {
				err = stage(ctx, out, response)
			}
			if err == nil || answered {
				return err
			}
			if !rescuable(ctx, err) {
				reportSkippedRescue(ctx, err)
				return err
			}
			return rescue(c, ctx, out, rescues, restore, err)
		}, nil
	}
}

// rescuable leaves out what no controller can answer: a request that has ended, a
// broken filter, and a failure with more than one cause, such as a failed rollback.
// Only the original context says the request has ended. A filter can cancel its own.
func rescuable(ctx context.Context, err error) bool {
	return ctx.Err() == nil && errtree.Single(err, nil) && !errors.Is(err, errFilterNext)
}

// reportSkippedRescue explains why an expected error became a plain 500. Wrapping it and
// its cause with %w twice is the usual reason. Its text may hold private data, so log
// only the type, as the report of the error itself does.
func reportSkippedRescue(ctx context.Context, err error) {
	if ctx.Err() == nil && !errors.Is(err, errFilterNext) {
		slog.WarnContext(ctx, "web: Rescue wasn't asked, because this error has several causes or a failed rollback. To rescue an error, wrap only that one with %w", "error_type", fmt.Sprintf("%T", err))
	}
}

func rescue[P any](c P, ctx context.Context, out *buffer, rescues []Filter[P], restore func(), failure error) error {
	for _, f := range rescues {
		restore()
		response, err := f.Rescue(c, filterContext(c, ctx), failure)
		if err == nil && response == nil {
			return errors.Join(failure, errRescueResponse)
		}
		if err == nil {
			err = stage(filterContext(c, ctx), out, response)
			if err == nil {
				if refusal := throttled(failure); refusal != nil && (out.status == http.StatusTooManyRequests || out.status == http.StatusServiceUnavailable) {
					refusal.addRetryAfter(out.frozen)
				}
				return nil
			}
			return errors.Join(failure, fmt.Errorf("web: rescue: %w", err))
		}
		if !passedOn(err, failure) {
			if errors.Is(err, failure) {
				return err
			}
			return errors.Join(failure, err)
		}
	}
	return failure
}

// passedOn reports whether a Rescue returned the failure it was given. Validation
// errors can be slices, which Go cannot compare.
func passedOn(err, failure error) bool {
	if given := reflect.ValueOf(failure); !given.Comparable() {
		//nolint:govet // The same value was handed over, and Go cannot compare it directly.
		return reflect.TypeOf(err) == given.Type() && reflect.DeepEqual(err, failure)
	}
	return errtree.Exact(err, failure)
}

// checkpoint returns a function that forgets what a failed action wrote. Headers
// from middleware and an unread notice survive. Fields set by filters do too, so a
// layout can still show who is signed in. A filter may have canceled the context it
// put on the request, so go back to the original request then.
func (c *Controller) checkpoint(out *buffer) func() {
	start, header := *out, out.header.Clone()
	notice, alert, request := c.Notice, c.Alert, c.Request
	return func() {
		*out = start
		out.header = header.Clone()
		c.Notice, c.Alert = notice, alert
		if c.Request.Context().Err() != nil {
			c.Request = request
		}
	}
}
