// Package web supplies resource conventions for ordinary net/http handlers.
package web

import (
	"database/sql"
	"errors"
	"net/http"
	"strconv"

	"github.com/jackc/pgx/v5"
)

type Paths string

func (p Paths) ResourcePath() Paths  { return p }
func (p Paths) New() string          { return string(p) + "/new" }
func (p Paths) Show(id int64) string { return string(p) + "/" + strconv.FormatInt(id, 10) }
func (p Paths) Edit(id int64) string { return p.Show(id) + "/edit" }

type Resource interface {
	ResourcePath() Paths
	Index(http.ResponseWriter, *http.Request)
	New(http.ResponseWriter, *http.Request)
	Create(http.ResponseWriter, *http.Request)
	Show(http.ResponseWriter, *http.Request)
	Edit(http.ResponseWriter, *http.Request)
	Update(http.ResponseWriter, *http.Request)
	Destroy(http.ResponseWriter, *http.Request)
}

// Resources registers all seven actions using the controller’s own paths.
func Resources(mux *http.ServeMux, c Resource) {
	p := c.ResourcePath()
	base := string(p)
	mux.HandleFunc("GET "+base, c.Index)
	mux.HandleFunc("GET "+p.New(), c.New)
	mux.HandleFunc("POST "+base, c.Create)
	mux.HandleFunc("GET "+base+"/{id}", c.Show)
	mux.HandleFunc("GET "+base+"/{id}/edit", c.Edit)
	mux.HandleFunc("PATCH "+base+"/{id}", c.Update)
	mux.HandleFunc("PUT "+base+"/{id}", c.Update)
	mux.HandleFunc("DELETE "+base+"/{id}", c.Destroy)
}

func ID(r *http.Request) (int64, error) {
	id, err := strconv.ParseInt(r.PathValue("id"), 10, 64)
	if err != nil || id < 1 {
		return 0, pgx.ErrNoRows
	}
	return id, nil
}

func Failure(w http.ResponseWriter, r *http.Request, err error) {
	if errors.Is(err, sql.ErrNoRows) || errors.Is(err, pgx.ErrNoRows) {
		http.NotFound(w, r)
		return
	}
	reportRequest(r, err)
	http.Error(w, "Could not complete the request. Please try again.", http.StatusInternalServerError)
}
