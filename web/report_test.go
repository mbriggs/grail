package web

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/jackc/pgx/v5"
	"grail/report"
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
