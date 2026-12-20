// Package web supplies resource conventions for ordinary net/http handlers.
package web

import (
	"context"
	"database/sql"
	"errors"
	"net/http"
	"strconv"
	"syscall"

	"github.com/mbriggs/grail/internal/errtree"
	"github.com/mbriggs/grail/params"
	"github.com/mbriggs/grail/report"
)

// WithID passes a positive {id} path parameter to an action after its
// Before filters have run. Missing or invalid IDs return the same error
// as ID without calling the action. The result can also feed Page.
func WithID[P controller, D any](action func(P, context.Context, int64) (D, error)) func(P, context.Context) (D, error) {
	return WithPathID("id", action)
}

// WithPathID passes a named positive path ID to an action after filters run.
func WithPathID[P controller, D any](name string, action func(P, context.Context, int64) (D, error)) func(P, context.Context) (D, error) {
	if name == "" || action == nil {
		panic("web: WithPathID requires a path name and action")
	}
	return func(c P, ctx context.Context) (D, error) {
		id, err := PathID(c.currentRequest(), name)
		if err != nil {
			var zero D
			return zero, err
		}
		return action(c, ctx, id)
	}
}

// ID reads a positive int64 from the id route parameter. Missing or invalid
// IDs return sql.ErrNoRows so Failure can respond with 404.
func ID(r *http.Request) (int64, error) {
	return PathID(r, "id")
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
	single := report.Single(err)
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
	if single && clientError(w, r, err) {
		return
	}
	reportRequest(r, current, err)
	if !writeErrorPage(w, r, http.StatusInternalServerError) {
		http.Error(w, "Could not complete the request. Please try again.", http.StatusInternalServerError)
	}
}

func clientError(w http.ResponseWriter, r *http.Request, err error) bool {
	if errors.Is(err, ErrInvalidJSON) || errors.Is(err, params.ErrIndexed) {
		w.WriteHeader(http.StatusBadRequest)
		return true
	}
	if errors.Is(err, params.ErrRowConflict) {
		http.Error(w, "The collection changed. Reload before editing.", http.StatusConflict)
		return true
	}
	if errors.Is(err, ErrUnsupportedMediaType) {
		w.WriteHeader(http.StatusUnsupportedMediaType)
		return true
	}
	var tooLarge *http.MaxBytesError
	if errors.As(err, &tooLarge) {
		http.Error(w, "Request too large.", http.StatusRequestEntityTooLarge)
		return true
	}
	if errors.Is(err, sql.ErrNoRows) {
		if !writeErrorPage(w, r, http.StatusNotFound) {
			http.NotFound(w, r)
		}
		return true
	}
	return false
}
