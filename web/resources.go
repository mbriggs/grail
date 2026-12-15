// Package web supplies resource conventions for ordinary net/http handlers.
package web

import (
	"context"
	"database/sql"
	"errors"
	"net/http"
	"strconv"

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
	if report.Single(err) {
		if errors.Is(r.Context().Err(), context.Canceled) && errors.Is(err, context.Canceled) {
			return
		}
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
	reportRequest(r, err)
	http.Error(w, "Could not complete the request. Please try again.", http.StatusInternalServerError)
}
