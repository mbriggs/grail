// Package web supplies resource conventions for ordinary net/http handlers.
package web

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"net/http"
	"strconv"
	"strings"
	"syscall"

	"github.com/mbriggs/grail/internal/errtree"
)

// recordID is the type of a table's key. An older table often has 32 bits.
type recordID interface{ int32 | int64 }

// WithID passes a positive {id} path parameter to an action after its
// Before filters have run. Invalid IDs, and those too large for the action's own
// type, return sql.ErrNoRows without calling the action. A route without {id} reports an error instead. The result can also feed Page.
func WithID[P controller, D any, K recordID](action func(P, context.Context, K) (D, error)) func(P, context.Context) (D, error) {
	return WithPathID("id", action)
}

// WithIDs passes the IDs of a nested route such as /products/{id}/reviews/{review}.
// Check in the query that the child belongs to the parent.
func WithIDs[P controller, D any](parent, child string, action func(c P, ctx context.Context, parent, child int64) (D, error)) func(P, context.Context) (D, error) {
	if parent == "" || child == "" || parent == child || action == nil {
		panic("web: WithIDs requires two different path names and an action")
	}
	return nameMethod(func(c P, ctx context.Context) (D, error) {
		var zero D
		outer, err := routeID(c.currentRequest(), parent)
		if err != nil {
			return zero, err
		}
		inner, err := routeID(c.currentRequest(), child)
		if err != nil {
			return zero, err
		}
		forgetReturn(c.currentRequest())
		out, err := action(c, ctx, outer, inner)
		noteReturn(c.currentRequest(), err, action)
		return out, err
	}, action)
}

// routeID reads one path ID and reports a route that has no such parameter.
func routeID(r *http.Request, name string) (int64, error) {
	id, err := PathID(r, name)
	if err != nil && missingParameter(r, name) {
		return 0, fmt.Errorf("web: route %q has no {%s} parameter", r.Pattern, name)
	}
	return id, err
}

// narrowID fits an ID to a key's type. A table can't hold a larger one.
func narrowID[K recordID](r *http.Request, name string) (K, error) {
	id, err := routeID(r, name)
	if err == nil && int64(K(id)) != id {
		err = sql.ErrNoRows
	}
	return K(id), err
}

// WithPathID passes a named positive path ID to an action after filters run.
// A route without that parameter reports an error instead of a 404.
func WithPathID[P controller, D any, K recordID](name string, action func(P, context.Context, K) (D, error)) func(P, context.Context) (D, error) {
	if name == "" || action == nil {
		panic("web: WithPathID requires a path name and action")
	}
	return nameMethod(func(c P, ctx context.Context) (D, error) {
		id, err := narrowID[K](c.currentRequest(), name)
		if err != nil {
			var zero D
			return zero, err
		}
		forgetReturn(c.currentRequest())
		out, err := action(c, ctx, id)
		noteReturn(c.currentRequest(), err, action)
		return out, err
	}, action)
}

// A test can call an action directly, without a pattern to check.
func missingParameter(r *http.Request, name string) bool {
	return r.Pattern != "" && r.PathValue(name) == "" &&
		!strings.Contains(r.Pattern, "{"+name+"}") && !strings.Contains(r.Pattern, "{"+name+"...}")
}

// PathID reads a positive int64 from a named route parameter, such as
// "room" in /rooms/{room}/messages/{id}. It never reads form or query
// values. Missing and invalid parameters return sql.ErrNoRows.
func PathID(r *http.Request, name string) (int64, error) {
	id, err := strconv.ParseInt(r.PathValue(name), 10, 64)
	if err != nil || id < 1 {
		return 0, sql.ErrNoRows
	}
	return id, nil
}

func Failure(w http.ResponseWriter, r *http.Request, err error) {
	failure(w, r, r, err)
}

// Only cancellation of the original request signals a disconnected client.
// A filter may cancel a child operation while the client is still waiting.
func failure(w http.ResponseWriter, r, current *http.Request, err error) {
	single := errtree.Single(err, nil)
	if single && errors.Is(r.Context().Err(), context.Canceled) && errors.Is(err, context.Canceled) {
		return
	}
	// Even if a later cleanup error was joined, a committed response
	// cannot be replaced with a second status or an error page.
	causes, _, complete := errtree.Inspect(err)
	for _, cause := range causes {
		//nolint:errorlint // Inspect only this node so cycles and depth stay bounded by Inspect.
		if delivery, ok := cause.(*deliveryError); ok {
			if single && (errors.Is(delivery, syscall.EPIPE) || errors.Is(delivery, syscall.ECONNRESET)) {
				return
			}
			reportRequest(r, current, err)
			return
		}
	}
	if !complete {
		reportRequest(r, current, err)
		return
	}
	if refusal := throttled(err); refusal != nil {
		refusal.respond(w)
		return
	}
	if single && clientError(w, r, clientStatus(err)) {
		return
	}
	reportRequest(r, current, err)
	attachCause(w, r, "Application error", err)
	if !writeErrorPage(w, r, http.StatusInternalServerError) {
		http.Error(w, "Could not complete the request. Please try again.", http.StatusInternalServerError)
	}
}

func clientError(w http.ResponseWriter, r *http.Request, status int) bool {
	switch status {
	case 0:
		return false
	case http.StatusConflict:
		http.Error(w, "The collection changed. Reload before editing.", status)
	case http.StatusRequestEntityTooLarge:
		http.Error(w, "Request too large.", status)
	case http.StatusNotFound:
		if !writeErrorPage(w, r, status) {
			http.NotFound(w, r)
		}
	default:
		w.WriteHeader(status)
	}
	return true
}
