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
	"github.com/mbriggs/grail/report"
)

// Paths builds links from a collection path and a numeric member ID.
type Paths string

func (p Paths) New() string          { return string(p) + "/new" }
func (p Paths) Show(id int64) string { return string(p) + "/" + strconv.FormatInt(id, 10) }
func (p Paths) Edit(id int64) string { return p.Show(id) + "/edit" }

// ID reads a positive int64 from the id route parameter. Missing or invalid
// IDs return sql.ErrNoRows so Failure can respond with 404.
func ID(r *http.Request) (int64, error) {
	id, err := strconv.ParseInt(r.PathValue("id"), 10, 64)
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
	causes, _ := errtree.Identities(err)
	for _, cause := range causes {
		if delivery, ok := cause.(*deliveryError); ok {
			if single && (errors.Is(delivery, syscall.EPIPE) || errors.Is(delivery, syscall.ECONNRESET)) {
				return
			}
			reportRequest(r, current, err)
			return
		}
	}
	if single {
		var tooLarge *http.MaxBytesError
		if errors.As(err, &tooLarge) {
			http.Error(w, "Request too large.", http.StatusRequestEntityTooLarge)
			return
		}
		if errors.Is(err, sql.ErrNoRows) {
			http.NotFound(w, r)
			return
		}
	}
	reportRequest(r, current, err)
	http.Error(w, "Could not complete the request. Please try again.", http.StatusInternalServerError)
}
