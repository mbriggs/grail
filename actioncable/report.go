package actioncable

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"net"
	"runtime/debug"

	"github.com/mbriggs/grail/internal/errtree"
	"github.com/mbriggs/grail/report"
)

func (s *Server) reports(ctx context.Context) context.Context {
	if s.Logger != nil || !report.Enabled(ctx) {
		ctx = report.WithSubscriber(ctx, "log", report.Log(s.Logger))
	}
	if s.OnError != nil {
		ctx = report.WithSubscriber(ctx, "actioncable", s.OnError)
	}
	return ctx
}

// Report at the callback boundary. Teardown can supersede an earlier error
// with a denial and a stopped producer can lose its handoff to the writer.
func reportFailure(ctx context.Context, op string, err error) {
	if err != nil && !expectedError(ctx, err) {
		report.Send(ctx, err, report.Options{Source: "application.action_cable." + op, Unhandled: true})
	}
}

func expectedError(ctx context.Context, err error) bool {
	return errtree.Single(err, func(e error) bool {
		//nolint:errorlint // Inspect this node only. Single handles wrapping and joins.
		if _, ok := e.(*writeFailure); ok {
			return true
		}
		if errtree.Exact(e, ErrReject) || errtree.Exact(e, ErrUnauthorized) || errtree.Exact(e, errCallbackPanic) {
			return true
		}
		return errors.Is(ctx.Err(), context.Canceled) && (errtree.Exact(e, context.Canceled) || errtree.Exact(e, context.Cause(ctx)))
	})
}

// A producer can return its send error. Keep a failed socket write
// distinct from the producer's own network and database failures.
type writeFailure struct{ error }

func (w *writeFailure) Unwrap() error { return w.error }

var errCallbackPanic = errors.New("actioncable: callback panicked")

func callbackPanic(ctx context.Context) error {
	// Never format a panic value. Subscribers receive the reporting stack.
	if report.Enabled(ctx) {
		report.Send(report.Scope(ctx), errCallbackPanic, report.Options{
			Source: "application.action_cable.panic", Unhandled: true,
		})
	} else {
		// Streams can also run outside a server.
		slog.ErrorContext(ctx, errCallbackPanic.Error(), "stack", string(debug.Stack()))
	}
	return errCallbackPanic
}

// A peer can close before the final handshake. Never log its close text.
func (c *session) logClose(ctx context.Context, err error) {
	if err != nil && !errors.Is(err, net.ErrClosed) {
		c.logger.DebugContext(ctx, "actioncable: closing WebSocket", "error_type", fmt.Sprintf("%T", err))
	}
}
