package web

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/jackc/pgx/v5"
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
			Failure(w, r, pgx.ErrNoRows)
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
	handler := ReportErrors(mux)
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
		if e.Handled || e.Err != failure || e.Source != "application.action_dispatch" || len(e.Fields) != 1 || e.Fields["route"] != "GET /invite/{token}" {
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
	r := httptest.NewRequest("GET", "/", nil)
	for _, raw := range []string{"", "0", "-1", "1.2", "9223372036854775808"} {
		r.SetPathValue("id", raw)
		id, err := ID(r)
		if id != 0 || !errors.Is(err, sql.ErrNoRows) {
			t.Fatalf("ID(%q) = %d, %v", raw, id, err)
		}
	}
	r.SetPathValue("id", "9223372036854775807")
	if id, err := ID(r); id != 9223372036854775807 || err != nil {
		t.Fatal(id, err)
	}
	for _, cause := range []error{sql.ErrNoRows, pgx.ErrNoRows} {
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
		{pgx.ErrNoRows, 404},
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
			if tc.err == context.Canceled {
				canceled, cancel := context.WithCancel(ctx)
				cancel()
				ctx = canceled
			}
			w := httptest.NewRecorder()
			r := httptest.NewRequestWithContext(ctx, "POST", "/", nil)
			err := fmt.Errorf("save: %w", joined)
			Failure(w, r, err)
			if errors.Is(err, cleanup) {
				if w.Code != 500 || len(reports) != 1 || reports[0] != err || strings.Contains(w.Body.String(), "private") {
					t.Errorf("%v: status %d, reports %v, body %q", err, w.Code, reports, w.Body)
				}
			} else if len(reports) != 0 || tc.status == 0 && w.Body.Len() != 0 || tc.status != 0 && w.Code != tc.status {
				t.Errorf("%v: status %d, reports %v", err, w.Code, reports)
			}
		}
	}
}
