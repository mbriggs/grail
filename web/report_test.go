package web

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"syscall"
	"testing"

	"github.com/mbriggs/grail/internal/errtree"
	"github.com/mbriggs/grail/report"
)

func TestReportErrors(t *testing.T) {
	var events []report.Event
	ctx := report.WithSubscriber(t.Context(), "test", func(_ context.Context, e report.Event) { events = append(events, e) })
	failure := errors.New("private error")
	mux := http.NewServeMux()
	mux.HandleFunc("GET /invite/{token}", func(w http.ResponseWriter, r *http.Request) {
		switch r.PathValue("token") {
		case "missing":
			Failure(w, r, sql.ErrNoRows)
		case "sqlite":
			Failure(w, r, fmt.Errorf("find: %w", sql.ErrNoRows))
		case "panic":
			panic(failure)
		case "abort":
			panic(http.ErrAbortHandler)
		case "both":
			Failure(w, r, failure)
			panic(failure)
		default:
			Failure(w, r, failure)
		}
	})
	handler := ReportErrors(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		ReportErrors(mux).ServeHTTP(w, r.Clone(r.Context()))
	}))
	request := func(token string, want any) {
		t.Helper()
		defer func() {
			if v := recover(); v != want {
				t.Errorf("panic %v, want %v", v, want)
			}
		}()
		w := httptest.NewRecorder()
		handler.ServeHTTP(w, httptest.NewRequestWithContext(ctx, "GET", "/invite/"+token+"?secret=1", nil))
		status := http.StatusInternalServerError
		if token == "missing" || token == "sqlite" {
			status = http.StatusNotFound
		}
		if strings.Contains(w.Body.String(), "private") || w.Code != status {
			t.Error(w)
		}
	}
	request("missing", nil)
	request("sqlite", nil)
	request("abort", http.ErrAbortHandler)
	if len(events) != 0 {
		t.Fatal(events)
	}
	request("first", nil)
	request("panic", failure)
	request("both", failure)
	if len(events) != 3 {
		t.Fatal(len(events))
	}
	for _, e := range events {
		if e.Handled || !errtree.Exact(e.Err, failure) || e.Source != "application.action_dispatch" || len(e.Fields) != 1 || e.Fields["route"] != "GET /invite/{token}" {
			t.Fatal(e.Fields)
		}
	}
}

func TestFailureBoundaries(t *testing.T) {
	var reports []error
	ctx := report.WithSubscriber(t.Context(), "test", func(_ context.Context, e report.Event) { reports = append(reports, e.Err) })
	// Streaming JSON handlers can hit the limit after dispatch.
	w := httptest.NewRecorder()
	r := httptest.NewRequestWithContext(ctx, "POST", "/", strings.NewReader("too long"))
	r.Body = http.MaxBytesReader(w, r.Body, 3)
	_, err := io.ReadAll(r.Body)
	if err == nil {
		t.Fatal("missing body limit")
	}
	Failure(w, r, fmt.Errorf("decode: %w", err))
	if w.Code != http.StatusRequestEntityTooLarge || len(reports) != 0 {
		t.Error(w.Code, reports)
	}

	canceled, cancel := context.WithCancel(ctx)
	cancel()
	aborted := r.WithContext(canceled)
	w = httptest.NewRecorder()
	Failure(w, aborted, fmt.Errorf("query: %w", canceled.Err()))
	if w.Body.Len() != 0 || len(w.Header()) != 0 || len(reports) != 0 {
		t.Error(w, reports)
	}

	// A canceled sub-operation on a live request is still an application error.
	reports = nil
	w = httptest.NewRecorder()
	Failure(w, r, context.Canceled)
	if w.Code != 500 || len(reports) != 1 || !errors.Is(reports[0], context.Canceled) {
		t.Error(w.Code, reports)
	}
}

func TestRouteID(t *testing.T) {
	r := httptest.NewRequestWithContext(t.Context(), "GET", "/?room=77", nil)
	r.SetPathValue("room", "42")
	if room, err := PathID(r, "room"); room != 42 || err != nil {
		t.Fatal(room, err)
	}
	for _, raw := range []string{"", "0", "-1", "1.2", "9223372036854775808"} {
		r.SetPathValue("id", raw)
		id, err := PathID(r, "id")
		if id != 0 || !errors.Is(err, sql.ErrNoRows) {
			t.Fatalf("ID(%q) = %d, %v", raw, id, err)
		}
	}
	r.SetPathValue("id", "9223372036854775807")
	if id, err := PathID(r, "id"); id != 9223372036854775807 || err != nil {
		t.Fatal(id, err)
	}
	for _, raw := range []string{"", "0", "-1", "1.2", "9223372036854775808"} {
		r.SetPathValue("room", raw)
		if id, err := PathID(r, "room"); id != 0 || !errors.Is(err, sql.ErrNoRows) {
			t.Fatal(raw, id, err)
		}
	}
	for _, cause := range []error{sql.ErrNoRows, fmt.Errorf("query: %w", sql.ErrNoRows)} {
		err := fmt.Errorf("lookup: %w", cause)
		if !errors.Is(err, sql.ErrNoRows) {
			t.Errorf("%T no longer wraps sql.ErrNoRows", cause)
		}
		w := httptest.NewRecorder()
		Failure(w, r, err)
		if w.Code != http.StatusNotFound {
			t.Errorf("wrapped %T: %d", cause, w.Code)
		}
	}
}

func TestFailureAfterRollback(t *testing.T) {
	cleanup := errors.New("private rollback failure")
	for _, tc := range []struct {
		err    error
		status int
	}{
		{fmt.Errorf("query: %w", sql.ErrNoRows), 404},
		{errInvalidJSON, 400},
		{errUnsupportedMediaType, 415},
		{&http.MaxBytesError{Limit: 1}, 413},
		{context.Canceled, 0},
	} {
		for _, joined := range []error{
			errors.Join(tc.err, nil),
			errors.Join(tc.err, cleanup),
			errors.Join(cleanup, tc.err),
			errors.Join(fmt.Errorf("nested: %w", errors.Join(tc.err, cleanup))),
		} {
			var reports []error
			ctx := report.WithSubscriber(t.Context(), "test", func(_ context.Context, e report.Event) { reports = append(reports, e.Err) })
			if errtree.Exact(tc.err, context.Canceled) {
				canceled, cancel := context.WithCancel(ctx)
				cancel()
				ctx = canceled
			}
			w := httptest.NewRecorder()
			r := httptest.NewRequestWithContext(ctx, "POST", "/", nil)
			err := fmt.Errorf("save: %w", joined)
			Failure(w, r, err)
			if errors.Is(err, cleanup) {
				if w.Code != 500 || len(reports) != 1 || !errtree.Exact(reports[0], err) || strings.Contains(w.Body.String(), "private") {
					t.Errorf("%v: status %d, reports %v, body %q", err, w.Code, reports, w.Body)
				}
			} else if len(reports) != 0 || tc.status == 0 && w.Body.Len() != 0 || tc.status != 0 && w.Code != tc.status {
				t.Errorf("%v: status %d, reports %v", err, w.Code, reports)
			}
		}
	}
}

// Record every attempted status and byte, including writes a normal recorder
// would silently ignore after the first WriteHeader.
type interruptedWriter struct {
	failure  error
	header   http.Header
	cancel   context.CancelFunc
	body     strings.Builder
	statuses []int
}

func (w *interruptedWriter) Header() http.Header    { return w.header }
func (w *interruptedWriter) WriteHeader(status int) { w.statuses = append(w.statuses, status) }
func (w *interruptedWriter) Write(p []byte) (int, error) {
	if w.body.Len() == 0 {
		if w.cancel != nil {
			w.cancel()
		}
		w.body.Write(p[:2])
		return 2, w.failure
	}
	return w.body.Write(p)
}

func TestDeliveryFailure(t *testing.T) {
	for _, tc := range []struct {
		cause  error
		name   string
		status int
		cancel bool
	}{
		{name: "disconnected", status: 201, cause: io.ErrClosedPipe, cancel: true},
		{name: "implicit", status: 0, cause: io.ErrClosedPipe, cancel: false},
		{name: "short", status: 201, cause: nil, cancel: false},
		{name: "canceled", status: 201, cause: context.Canceled, cancel: true},
		{name: "lookup sentinel", status: 201, cause: sql.ErrNoRows, cancel: false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var reports []report.Event
			ctx := report.WithSubscriber(t.Context(), "sink", func(ctx context.Context, e report.Event) {
				if err := ctx.Err(); err != nil {
					t.Errorf("report canceled: %v", err)
				}
				reports = append(reports, e)
			})
			ctx, cancel := context.WithCancel(ctx)
			defer cancel()
			w := &interruptedWriter{header: make(http.Header), failure: tc.cause}
			if tc.cancel {
				w.cancel = cancel
			}
			mux := http.NewServeMux()
			mux.HandleFunc("GET /orders/{id}", Action(Controller{}, func(*Controller, context.Context) (Response, error) {
				return func(out http.ResponseWriter) error {
					out.Header().Set("Content-Type", "text/plain")
					if tc.status != 0 {
						out.WriteHeader(tc.status)
					}
					_, err := io.WriteString(out, "done")
					return err
				}, nil
			}))
			ReportErrors(mux).ServeHTTP(w, httptest.NewRequestWithContext(ctx, "GET", "/orders/123", nil))
			status := tc.status
			if status == 0 {
				status = 200
			}
			if len(w.statuses) != 1 || w.statuses[0] != status || w.body.String() != "do" || w.header.Get("Content-Type") != "text/plain" {
				t.Errorf("statuses %v body %q headers %v", w.statuses, w.body.String(), w.header)
			}
			if errtree.Exact(tc.cause, context.Canceled) {
				if len(reports) != 0 {
					t.Fatal(reports)
				}
				return
			}
			cause := tc.cause
			if cause == nil {
				cause = io.ErrShortWrite
			}
			if len(reports) != 1 || !errors.Is(reports[0].Err, cause) || reports[0].Fields["route"] != "GET /orders/{id}" {
				t.Fatalf("reports %v", reports)
			}
		})
	}
}

func TestWrappedDeliveryFailure(t *testing.T) {
	var reports []error
	ctx := report.WithSubscriber(t.Context(), "test", func(_ context.Context, e report.Event) { reports = append(reports, e.Err) })
	req := httptest.NewRequestWithContext(ctx, "GET", "/", nil)
	cleanup := errors.New("cleanup")
	w := &interruptedWriter{header: make(http.Header), failure: io.ErrClosedPipe}
	err := Send(ctx, w, func(out http.ResponseWriter) error { _, err := io.WriteString(out, "done"); return err })
	if !errors.Is(err, io.ErrClosedPipe) {
		t.Fatal(err)
	}
	joined := errors.Join(cleanup, fmt.Errorf("send: %w", err))
	Failure(w, req, joined)
	if len(w.statuses) != 1 || w.body.String() != "do" || len(reports) != 1 || !errtree.Exact(reports[0], joined) {
		t.Fatal(w, reports)
	}
	// The identical cause before commit still permits the ordinary error response.
	rec := httptest.NewRecorder()
	err = Send(ctx, rec, func(out http.ResponseWriter) error {
		out.Header().Set("Location", "/private")
		out.WriteHeader(201)
		return io.ErrClosedPipe
	})
	Failure(rec, req, err)
	if rec.Code != 500 || rec.Header().Get("Location") != "" || len(reports) != 2 {
		t.Fatal(rec, reports)
	}
}

func TestDirectReport(t *testing.T) {
	var logs strings.Builder
	previous := slog.Default()
	defer slog.SetDefault(previous)
	slog.SetDefault(slog.New(slog.NewTextHandler(&logs, nil)))
	handler := ReportErrors(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		report.Send(r.Context(), errors.New("private failure"), report.Options{Source: "app.download", Fields: report.Fields{"route": r.URL.String()}})
	}))
	r := httptest.NewRequestWithContext(t.Context(), "GET", "/private?token=private", nil)
	w := httptest.NewRecorder()
	RequestIDs(handler).ServeHTTP(w, r)
	id := w.Header().Get("X-Request-ID")
	if id == "" || !strings.Contains(logs.String(), "request_id="+id) || !strings.Contains(logs.String(), "source=app.download") || strings.Contains(logs.String(), "private") {
		t.Fatalf("unexpected fallback log %q", logs.String())
	}
	// A tracker leaves the log alone. Only a subscriber called log replaces it.
	calls := 0
	count := func(context.Context, report.Event) { calls++ }
	tracked := report.WithSubscriber(r.Context(), "tracker", count)
	for name, test := range map[string]struct {
		ctx          func() context.Context
		calls, lines int
	}{
		"tracker":     {func() context.Context { return tracked }, 1, 1},
		"own log":     {func() context.Context { return report.WithSubscriber(tracked, "log", count) }, 2, 0},
		"no log":      {func() context.Context { return report.WithSubscriber(tracked, "log", nil) }, 1, 0},
		"only no log": {func() context.Context { return report.WithSubscriber(r.Context(), "log", nil) }, 0, 0},
	} {
		logs.Reset()
		calls = 0
		handler.ServeHTTP(httptest.NewRecorder(), r.WithContext(test.ctx()))
		if calls != test.calls || strings.Count(logs.String(), "\n") != test.lines {
			t.Error(name, calls, logs.String())
		}
	}
	// An error that a handler returns takes another path to the same subscribers.
	logs.Reset()
	fail := ReportErrors(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { Failure(w, r, errors.New("private failure")) }))
	fail.ServeHTTP(httptest.NewRecorder(), r.WithContext(report.WithSubscriber(tracked, "log", nil)))
	if logs.Len() != 0 {
		t.Error("logged although that was turned off", logs.String())
	}
	fail.ServeHTTP(httptest.NewRecorder(), r.WithContext(tracked))
	if strings.Count(logs.String(), "\n") != 1 || strings.Contains(logs.String(), "private") {
		t.Error(logs.String())
	}
}

func TestClientDisconnect(t *testing.T) {
	for _, cause := range []error{syscall.EPIPE, syscall.ECONNRESET} {
		var events []report.Event
		ctx := report.WithSubscriber(t.Context(), "test", func(_ context.Context, e report.Event) { events = append(events, e) })
		r := httptest.NewRequestWithContext(ctx, "GET", "/", nil)
		write := &net.OpError{Op: "write", Net: "tcp", Err: os.NewSyscallError("write", cause)}
		w := &interruptedWriter{header: make(http.Header), failure: write}
		err := Send(ctx, w, func(out http.ResponseWriter) error { _, err := io.WriteString(out, "done"); return err })
		if !errors.Is(err, cause) {
			t.Fatal(err)
		}
		Failure(w, r, fmt.Errorf("send: %w", err))
		if len(events) != 0 || len(w.statuses) != 1 || w.statuses[0] != 200 {
			t.Errorf("%v: statuses %v reports %d", cause, w.statuses, len(events))
		}
		events = nil
		Failure(w, r, errors.Join(err, errors.New("cleanup failed")))
		if len(events) != 1 || len(w.statuses) != 1 {
			t.Fatal(events, w.statuses)
		}
		// The same socket error from an upstream dependency still fails the request.
		rec := httptest.NewRecorder()
		Failure(rec, r, write)
		if rec.Code != 500 || len(events) != 2 {
			t.Fatal(rec.Code, events)
		}
	}
}

type reportController struct {
	Controller
	cancel  context.CancelFunc
	failure error
	mode    string
}

func (*reportController) Filters() Filters[*reportController] {
	return Filters[*reportController]{{Before: func(c *reportController, ctx context.Context) (Response, error) {
		ctx = report.WithFields(ctx, report.Fields{"area": "orders", "private": c.Request.PathValue("id")})
		if c.mode == "child" {
			child, stop := context.WithCancel(ctx)
			stop()
			ctx = child
		}
		c.Request = c.Request.WithContext(ctx)
		return nil, nil
	}}}
}

func TestFilterReports(t *testing.T) {
	for _, mode := range []string{"action", "panic", "nested", "rollback", "cancel", "direct", "child"} {
		t.Run(mode, func(t *testing.T) {
			ctx, cancel := context.WithCancel(t.Context())
			defer cancel()
			failure := errors.New("failure")
			var events []report.Event
			ctx = report.WithSubscriber(ctx, "capture", func(ctx context.Context, e report.Event) {
				if ctx.Err() != nil {
					t.Error("report inherited cancellation")
				}
				events = append(events, e)
			})
			ctx = report.WithMiddleware(ctx, func(_ context.Context, e report.Event) report.Fields {
				delete(e.Fields, "private")
				return e.Fields
			})
			actions := BindActions(reportController{cancel: cancel, failure: failure, mode: mode}, Methods[*reportController]{Show: func(c *reportController, ctx context.Context) (Response, error) {
				switch mode {
				case "nested":
					c.Request.Pattern = "private"
					panic(c.failure)
				case "panic":
					panic(c.failure)
				case "rollback":
					c.cancel()
					return nil, errors.Join(context.Canceled, c.failure)
				case "cancel":
					c.cancel()
					return nil, ctx.Err()
				case "direct":
					report.Send(ctx, c.failure, report.Options{})
					return nil, c.failure
				default:
					return nil, c.failure
				}
			}})
			mux := http.NewServeMux()
			mux.HandleFunc("GET /orders/{id}", actions.Show)
			if mode == "nested" {
				outer := http.NewServeMux()
				outer.Handle("/", FormProtection{}.Handler(mux))
				mux = outer
			}
			w := httptest.NewRecorder()
			r := httptest.NewRequestWithContext(ctx, "GET", "/orders/secret?key=private", nil)
			panics := mode == "panic" || mode == "nested"
			func() {
				defer func() {
					v := recover()
					got, _ := v.(error)
					if (panics && !errtree.Exact(got, failure)) || (!panics && v != nil) {
						t.Errorf("unexpected panic %v", v)
					}
				}()
				RequestIDs(ReportErrors(mux)).ServeHTTP(w, r)
			}()
			if mode == "cancel" {
				if len(events) != 0 || w.Body.Len() != 0 {
					t.Fatal("client cancellation was reported")
				}
				return
			}
			want := 1
			if mode == "direct" {
				want = 2
			}
			if len(events) != want {
				t.Fatalf("%d reports", len(events))
			}
			if mode == "direct" && (!events[0].Handled || events[1].Handled) {
				t.Fatalf("expected handled warning then unhandled failure: %+v", events)
			}
			e := events[len(events)-1]
			id := w.Header().Get("X-Request-ID")
			if mode == "child" {
				failure = context.Canceled
			}
			if !errors.Is(e.Err, failure) || e.Fields["area"] != "orders" || id == "" || e.Fields["request_id"] != id || e.Fields["private"] != "" {
				t.Fatalf("wrong report fields %v", e.Fields)
			}
			if e.Fields["route"] != "GET /orders/{id}" {
				t.Fatalf("route %q", e.Fields["route"])
			}
			if !panics && w.Code != 500 {
				t.Fatal(w.Code)
			}
		})
	}
}

type wrappedReports struct{ Controller }

func (*wrappedReports) Filters() Filters[*wrappedReports] {
	return Filters[*wrappedReports]{
		{After: func(c *wrappedReports, ctx context.Context) error {
			report.Send(ctx, errors.New("after"), report.Options{})
			return nil
		}},
		{Around: func(c *wrappedReports, ctx context.Context, next func() error) error {
			c.Request = c.Request.WithContext(report.WithFields(ctx, report.Fields{"around": "yes"}))
			return next()
		}},
		{Before: func(c *wrappedReports, ctx context.Context) (Response, error) {
			c.Request = c.Request.WithContext(report.WithFields(ctx, report.Fields{"before": "yes"}))
			return nil, nil
		}},
	}
}

func TestWrappedFilterReports(t *testing.T) {
	var reports []report.Event
	ctx := report.WithSubscriber(t.Context(), "capture", func(_ context.Context, e report.Event) { reports = append(reports, e) })
	actions := BindActions(wrappedReports{}, Methods[*wrappedReports]{Show: func(c *wrappedReports, ctx context.Context) (Response, error) {
		report.Send(ctx, errors.New("action"), report.Options{})
		return func(w http.ResponseWriter) error { w.WriteHeader(204); return nil }, nil
	}})
	w := httptest.NewRecorder()
	r := httptest.NewRequestWithContext(ctx, "GET", "/", nil)
	ReportErrors(actions.Show).ServeHTTP(w, r)
	if w.Code != 204 || len(reports) != 2 {
		t.Fatal(w.Code, len(reports))
	}
	for i, want := range []string{"action", "after"} {
		e := reports[i]
		if e.Err.Error() != want || e.Fields["around"] != "yes" || e.Fields["before"] != "yes" {
			t.Fatal(want, e.Fields)
		}
	}
}

func TestAppReportEnvironment(t *testing.T) {
	var logs strings.Builder
	previous := slog.Default()
	defer slog.SetDefault(previous)
	slog.SetDefault(slog.New(slog.NewTextHandler(&logs, nil)))
	api, public := http.NewServeMux(), http.NewServeMux()
	failure := func(w http.ResponseWriter, r *http.Request) {
		Failure(w, r, errors.New("private failure"))
	}
	api.HandleFunc("POST /api/{id}", failure)
	public.HandleFunc("POST /public/{id}", failure)
	for _, mode := range []string{"development", "production"} {
		env := map[string]string{"GRAIL_ENV": mode, "GRAIL_ALLOWED_HOSTS": "shop.example", "GRAIL_TRUSTED_PROXIES": "10.0.0.0/8"}
		ctx := t.Context()
		if mode == "development" {
			env["GRAIL_DEBUG_ERRORS"] = "1"
		} else {
			// The production app must also clear inherited development diagnostics.
			local := map[string]string{"GRAIL_ENV": "development", "GRAIL_DEBUG_ERRORS": "1"}
			ctx = report.WithEnvironment(ctx, func(k string) string { return local[k] })
		}
		handler, err := (App{Env: func(k string) string { return env[k] }, API: api, Public: public}).Handler(nil)
		if err != nil {
			t.Fatal(err)
		}
		clear(env)
		for _, prefix := range []string{"/public", "/api"} {
			logs.Reset()
			w := httptest.NewRecorder()
			req := httptest.NewRequestWithContext(ctx, "POST", "https://shop.example"+prefix+"/secret", nil)
			ReportErrors(handler).ServeHTTP(w, req)
			id := w.Header().Get("X-Request-ID")
			output := logs.String()
			if w.Code != 500 || strings.Contains(w.Body.String(), "private") {
				t.Errorf("%s response: %d %s", mode, w.Code, w.Body)
			}
			if strings.Contains(output, "secret") || strings.Contains(output, "private failure") != (mode == "development") {
				t.Errorf("%s diagnostics: %s", mode, output)
			}
			if id == "" || !strings.Contains(output, id) || !strings.Contains(output, prefix+"/{id}") {
				t.Errorf("missing request details: %s", output)
			}
		}
	}
}
