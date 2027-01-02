package web

import (
	"context"
	"database/sql"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"strconv"
	"syscall"
	"testing"

	"github.com/mbriggs/grail/report"
)

func TestErrorPageDelivery(t *testing.T) {
	pages := errorPages{NotFound: "<title>Missing</title>"}
	for _, tc := range []struct {
		failure error
		want    error
		method  string
	}{
		{io.ErrClosedPipe, io.ErrClosedPipe, http.MethodGet},
		{nil, io.ErrShortWrite, http.MethodGet},
		{syscall.EPIPE, nil, http.MethodGet},
		{io.ErrClosedPipe, nil, http.MethodHead},
	} {
		var reports []error
		ctx := report.WithSubscriber(t.Context(), "capture", func(_ context.Context, event report.Event) {
			reports = append(reports, event.Err)
		})
		w := &interruptedWriter{header: make(http.Header), failure: tc.failure}
		r := httptest.NewRequestWithContext(ctx, tc.method, "/unknown", nil)
		r.Header.Set("Accept", HTML)
		pages.handler(http.NewServeMux()).ServeHTTP(w, r)
		if len(w.statuses) != 1 || w.statuses[0] != http.StatusNotFound {
			t.Fatalf("attempted a second status: %v", w.statuses)
		}
		if (w.body.Len() == 0) != (tc.method == http.MethodHead) {
			t.Fatal("wrong error page body", tc.method, w.body.String())
		}
		if tc.want == nil {
			if len(reports) != 0 {
				t.Fatal("unexpected error page reports", reports)
			}
		} else if len(reports) != 1 || !errors.Is(reports[0], tc.want) {
			t.Fatalf("error page delivery reports %v, want %v", reports, tc.want)
		}
	}
}

func TestErrorPages(t *testing.T) {
	const missing = "<title>Gone</title>"
	const broken = "<title>Try later</title>"
	pages := App{NotFound: missing, InternalServerError: broken}
	mux := http.NewServeMux()
	mux.HandleFunc("GET /orders/{id}", func(w http.ResponseWriter, r *http.Request) {
		switch r.PathValue("id") {
		case "missing":
			Failure(w, r, sql.ErrNoRows)
		case "broken":
			Failure(w, r, errors.Join(sql.ErrNoRows, errors.New("private rollback error")))
		default:
			http.Error(w, "order unavailable", 404)
		}
	})
	handler, err := pages.Handler(mux)
	if err != nil {
		t.Fatal(err)
	}
	const turboForm = TurboStream + ", text/html, application/xhtml+xml"
	for _, tc := range []struct {
		method, path, accept string
		body                 string
		status               int
	}{
		{method: "GET", path: "/unknown", accept: "text/html,*/*", status: 404, body: missing},
		{method: "GET", path: "/orders/missing", accept: HTML, status: 404, body: missing},
		{method: "GET", path: "/orders/broken", accept: HTML, status: 500, body: broken},
		{method: "HEAD", path: "/orders/broken", accept: HTML, status: 500, body: ""},
		{method: "GET", path: "/unknown", accept: "*/*", status: 404, body: "404 page not found\n"},
		{method: "GET", path: "/orders/missing", accept: "application/json,text/html;q=0.5", status: 404, body: "404 page not found\n"},
		{method: "GET", path: "/orders/missing", accept: turboForm, status: 404, body: missing},
		{method: "GET", path: "/orders/broken", accept: turboForm, status: 500, body: broken},
		{method: "GET", path: "/orders/missing", accept: TurboStream, status: 404, body: "404 page not found\n"},
		{method: "GET", path: "/orders/broken", accept: "", status: 500, body: "Could not complete the request. Please try again.\n"},
		{method: "GET", path: "/orders/custom", accept: HTML, status: 404, body: "order unavailable\n"},
		{method: "OPTIONS", path: "/orders/missing", accept: HTML, status: 405, body: "Method Not Allowed\n"},
	} {
		r := httptest.NewRequestWithContext(t.Context(), tc.method, tc.path, nil)
		r.Header.Set("Accept", tc.accept)
		w := httptest.NewRecorder()
		handler.ServeHTTP(w, r)
		if w.Code != tc.status || w.Body.String() != tc.body {
			t.Errorf("%v: got %d %q", tc, w.Code, w.Body.String())
		}
		if tc.body == missing || tc.body == broken || tc.method == "HEAD" {
			size := len(tc.body)
			if tc.method == "HEAD" {
				size = len(broken)
			}
			if w.Header().Get("Cache-Control") != "no-store" || w.Header().Get("Content-Length") != strconv.Itoa(size) ||
				w.Header().Get("Content-Type") != "text/html; charset=utf-8" || w.Header().Get("Vary") != "Accept" {
				t.Errorf("%v: headers %v", tc, w.Header())
			}
		}
	}
}

func TestErrorPagesPreserveHandler(t *testing.T) {
	mux := http.NewServeMux()
	mux.HandleFunc("GET /files/", func(w http.ResponseWriter, r *http.Request) {
		Failure(w, r, sql.ErrNoRows)
	})
	app := errorPages{InternalServerError: "unavailable"}.handler(mux)
	for _, path := range []string{"/files", "/files/x", "/other"} {
		r := httptest.NewRequestWithContext(t.Context(), "GET", path, nil)
		r.Header.Set("Accept", HTML)
		want, got := httptest.NewRecorder(), httptest.NewRecorder()
		mux.ServeHTTP(want, r.Clone(r.Context()))
		app.ServeHTTP(got, r)
		if got.Code != want.Code || got.Body.String() != want.Body.String() || got.Header().Get("Location") != want.Header().Get("Location") {
			t.Errorf("%s: got %d %s, want %d %s", path, got.Code, got.Body, want.Code, want.Body)
		}
	}
}

func TestErrorPageAfterCommit(t *testing.T) {
	w := &interruptedWriter{header: make(http.Header), failure: io.ErrClosedPipe}
	r := httptest.NewRequestWithContext(t.Context(), "GET", "/orders", nil)
	r.Header.Set("Accept", HTML)
	pages := errorPages{InternalServerError: "<title>Try later</title>"}
	pages.handler(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		err := Send(r.Context(), w, func(out http.ResponseWriter) error {
			_, err := io.WriteString(out, "done")
			return err
		})
		Failure(w, r, err)
	})).ServeHTTP(w, r)
	if len(w.statuses) != 1 || w.statuses[0] != 200 || w.body.String() != "do" {
		t.Fatal(w.statuses, w.body.String())
	}
}

// Wrap hides the mux, but its unmatched paths still get the page.
func TestNotFoundPageWithWrap(t *testing.T) {
	t.Parallel()
	app := App{NotFound: "<h1>Nothing here</h1>"}
	app.Wrap = func(next http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			w.Header().Set("X-Wrapped", "yes")
			next.ServeHTTP(w, r)
		})
	}
	handler, err := app.Handler(http.NewServeMux())
	if err != nil {
		t.Fatal(err)
	}
	r := httptest.NewRequestWithContext(t.Context(), "GET", "/missing", nil)
	r.Header.Set("Accept", HTML)
	w := httptest.NewRecorder()
	handler.ServeHTTP(w, r)
	if w.Code != 404 || w.Body.String() != app.NotFound || w.Header().Get("X-Wrapped") != "yes" {
		t.Fatal(w.Code, w.Header(), w.Body.String())
	}
}
