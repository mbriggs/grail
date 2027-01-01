package web

import "net/http"

// keepDrafts gives drafts.js the address of the next page without sending it there, so
// that the page loads once and still has its message. Every other request passes through.
func keepDrafts(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method == http.MethodPost && r.Header.Get("X-Keep-Draft") != "" {
			w = &draftWriter{ResponseWriter: w}
		}
		next.ServeHTTP(w, r)
	})
}

type draftWriter struct {
	http.ResponseWriter
	redirected bool
}

func (w *draftWriter) Unwrap() http.ResponseWriter { return w.ResponseWriter }

func (w *draftWriter) WriteHeader(status int) {
	if target := w.Header().Get("Location"); target != "" && status >= 300 && status < 400 {
		w.Header().Del("Location")
		w.Header().Del("Content-Length")
		w.Header().Set("X-Location", target)
		w.redirected, status = true, http.StatusNoContent
	}
	w.ResponseWriter.WriteHeader(status)
}

// A redirect's short page has no place in an answer without content.
func (w *draftWriter) Write(data []byte) (int, error) {
	if w.redirected {
		return len(data), nil
	}
	return w.ResponseWriter.Write(data)
}
