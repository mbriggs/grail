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

	"github.com/mbriggs/grail/internal/errtree"
	"github.com/mbriggs/grail/params"
	"github.com/mbriggs/grail/report"
)

func TestClientErrors(t *testing.T) {
	stale := errors.New("review the edit")
	cleanup := errors.New("private detail")
	wrapped := fmt.Errorf("secret: %w", stale)
	failed := &errtree.RollbackError{OpErr: cleanup, RollbackErr: stale}
	status := ClientErrors{stale: http.StatusConflict}
	if code := status.Status(nil); code != 0 || ErrorStatus(nil) != 0 {
		t.Fatal("nil classified as failure")
	}
	if response, err := status.Respond(nil); response != nil || err != nil {
		t.Fatal("nil rejection", err)
	}
	if code := (ClientErrors{wrapped: 400, stale: 403}).Status(wrapped); code != 500 {
		t.Fatal("conflicting codes", code)
	}
	for _, code := range []int{0, 200, 302, 500} {
		if got := (ClientErrors{stale: code}).Status(stale); got != 500 {
			t.Errorf("code %d returned %d", code, got)
		}
	}
	for _, cause := range []error{stale, wrapped, errors.Join(wrapped, nil)} {
		if message, ok := ValidationMessage(cause, nil, stale); !ok || message != stale.Error() {
			t.Fatal(message, ok)
		}
		response, err := status.Respond(cause)
		if err != nil || response == nil {
			t.Fatal("did not recognize wrapped error", err)
		}
		w := httptest.NewRecorder()
		if sendErr := response(w); sendErr != nil || w.Code != 409 || w.Body.Len() != 0 {
			t.Fatal(sendErr, w)
		}
	}
	for _, cause := range []error{errors.Join(wrapped, cleanup), fmt.Errorf("outer: %w", failed)} {
		if message, ok := ValidationMessage(cause, stale, cleanup); ok || message != "" {
			t.Fatal("exposed combined failure", message)
		}
		if code := status.Status(cause); code != 500 {
			t.Fatal("misclassified failure", code)
		}
		if response, err := status.Respond(cause); response != nil || !errors.Is(err, cause) {
			t.Fatal("lost failure", err)
		}
		if response, err := InvalidInput(cause); response != nil || !errors.Is(err, cause) {
			t.Fatal("lost input failure", err)
		}
	}
	if response, err := status.Respond(sql.ErrNoRows); response != nil || !errors.Is(err, sql.ErrNoRows) {
		t.Fatal("swallowed missing row", err)
	}
}

func TestErrorStatus(t *testing.T) {
	cases := []struct {
		err  error
		want int
	}{
		{errInvalidJSON, 400},
		{fmt.Errorf("bad: %w", params.ErrIndexed), 400},
		{fmt.Errorf("name: %w", params.ErrScalar), 400},
		{errUnexpectedFile, 400},
		{sql.ErrNoRows, 404},
		{params.ErrRowConflict, 409},
		{&http.MaxBytesError{Limit: 1}, 413},
		{errUnsupportedMediaType, 415},
		{errors.New("unknown"), 500},
		{errors.Join(errInvalidJSON, sql.ErrNoRows), 500},
		{&errtree.RollbackError{OpErr: sql.ErrNoRows, RollbackErr: errInvalidJSON}, 500},
	}
	for _, tc := range cases {
		code := ErrorStatus(tc.err)
		w := httptest.NewRecorder()
		var events []report.Event
		ctx := report.WithSubscriber(t.Context(), "capture", func(_ context.Context, event report.Event) {
			events = append(events, event)
		})
		Failure(w, httptest.NewRequestWithContext(ctx, "POST", "/", nil), tc.err)
		if code != tc.want || w.Code != tc.want {
			t.Errorf("%v gave status %d, response %d, want %d", tc.err, code, w.Code, tc.want)
		}
		if tc.want == 500 {
			if len(events) != 1 || events[0].Handled || !errors.Is(events[0].Err, tc.err) {
				t.Errorf("lost report for %v", tc.err)
			}
		} else if len(events) != 0 {
			t.Errorf("reported client error %v", tc.err)
		}
	}
}

func TestParamStatus(t *testing.T) {
	t.Parallel()
	for _, query := range []string{"", "n=", "n=abc", "n=9223372036854775808", "n=1&n=2"} {
		r := httptest.NewRequestWithContext(t.Context(), "POST", "/", strings.NewReader(query))
		r.Header.Set("Content-Type", "application/x-www-form-urlencoded")
		if err := r.ParseForm(); err != nil {
			t.Fatal(err)
		}
		if _, err := ParamInt64(r, "n"); ErrorStatus(err) != 400 {
			t.Errorf("%q: %v", query, err)
		}
	}
}
