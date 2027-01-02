package web

import (
	"context"
	"io"
	"net/http"
	"strconv"
)

// errorPages holds trusted static HTML for browser failures. Empty pages
// keep the plain text defaults. Pages need no database or working renderer.
type errorPages struct {
	NotFound, InternalServerError string
}

type errorPagesKey struct{}

// handler supplies pages to Failure and Grail route misses. Wrap a ServeMux
// directly to include its unmatched paths. Explicit responses from matched
// handlers, including validation failures, pass through unchanged.
func (p errorPages) handler(next http.Handler) http.Handler {
	if mux, ok := next.(*http.ServeMux); ok {
		next = NewRoutes(mux).Handler()
	}
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		next.ServeHTTP(w, r.WithContext(context.WithValue(r.Context(), errorPagesKey{}, &p)))
	})
}

func writeErrorPage(w http.ResponseWriter, r *http.Request, status int) bool {
	p, _ := r.Context().Value(errorPagesKey{}).(*errorPages)
	if p == nil {
		return false
	}
	page := p.NotFound
	if status == http.StatusInternalServerError {
		page = p.InternalServerError
	}
	if page == "" {
		return false
	}
	h := w.Header()
	vary(h, "Accept")
	// Turbo names its streams before HTML, and shows only an HTML page after a failed form.
	if negotiate(r, "text/plain", JSON, HTML) != HTML {
		return false
	}
	h.Set("Content-Type", "text/html; charset=utf-8")
	h.Set("Content-Length", strconv.Itoa(len(page)))
	h.Set("Cache-Control", "no-store")
	h.Set("X-Content-Type-Options", "nosniff")
	w.WriteHeader(status)
	if r.Method != http.MethodHead {
		// #nosec G705 -- errorPages supplies a trusted static document with no substitutions.
		n, err := io.WriteString(w, page)
		if err == nil && n != len(page) {
			err = io.ErrShortWrite
		}
		if err != nil {
			// The status is committed. Reuse the disconnect policy for
			// controller delivery errors without rendering a second page.
			failure(w, r, r, &deliveryError{err}, false, writeFailure)
		}
	}
	return true
}
