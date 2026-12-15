package web

import (
	"context"
	"errors"
	"fmt"
	"net/http/httptest"
	"strings"
	"testing"

	"grail/examples/campfire/chat"
	"grail/report"
)

func TestRoomFailureResponse(t *testing.T) {
	wrapped := fmt.Errorf("private context: %w", chat.ErrBody)
	cleanup := errors.New("private rollback diagnostic")
	for _, tc := range []struct {
		err    error
		status int
	}{
		{chat.ErrBody, 422},
		{wrapped, 422},
		{errors.Join(wrapped, cleanup), 500},
		{fmt.Errorf("outer: %w", errors.Join(cleanup, chat.ErrForbidden)), 500},
	} {
		w := httptest.NewRecorder()
		var events []report.Event
		ctx := report.WithSubscriber(t.Context(), "test", func(_ context.Context, e report.Event) {
			events = append(events, e)
		})
		roomActionFailure(w, httptest.NewRequestWithContext(ctx, "POST", "/", nil), tc.err)
		if tc.status == 500 {
			if len(events) != 1 || events[0].Handled || !errors.Is(events[0].Err, cleanup) {
				t.Fatalf("lost rollback diagnostic: %v", events)
			}
		} else if len(events) != 0 {
			t.Fatalf("reported ordinary validation: %v", events)
		}
		body := w.Body.String()
		if w.Code != tc.status || strings.Contains(body, "private") || strings.Contains(body, chat.ErrBody.Error()) != (tc.status == 422) {
			t.Errorf("expected %d, got %d %q", tc.status, w.Code, body)
		}
	}
}
