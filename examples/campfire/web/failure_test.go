package web

import (
	"context"
	"errors"
	"fmt"
	"net/http/httptest"
	"os"
	"strings"
	"testing"

	"github.com/jackc/pgx/v5"
	"github.com/mbriggs/grail/examples/campfire/chat"
	"github.com/mbriggs/grail/internal/testdb"
	"github.com/mbriggs/grail/record"
	"github.com/mbriggs/grail/report"
	"github.com/mbriggs/grail/web"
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

func TestActionRollbackFailure(t *testing.T) {
	ctx, db := t.Context(), testdb.Postgres(t, os.DirFS("../db/migrate"))
	_, err := db.Exec(ctx, "INSERT INTO users(name,email_address,password_digest) VALUES ('Ada','ada@example.org','unused')")
	if err != nil {
		t.Fatal(err)
	}
	// A former admin and a missing room each cause ordinary rejections
	// after acquiring the user lock. Neither can explain a failed rollback.
	actor := chat.User{ID: 1, Role: "administrator", Status: "active"}
	for _, tc := range []struct {
		name   string
		status int
		cause  error
		run    func(record.DB) error
	}{
		{"account", 403, chat.ErrForbidden, func(db record.DB) error { return chat.ResetJoinCode(ctx, db, actor) }},
		{"direct", 302, pgx.ErrNoRows, func(db record.DB) error { return chat.RemoveRoom(ctx, db, actor, 1, true) }},
		{"message", 404, pgx.ErrNoRows, func(db record.DB) error { return actor.DeleteMessage(ctx, db, 1, 1) }},
		{"read", 404, pgx.ErrNoRows, func(db record.DB) error { return actor.Read(ctx, db, 1, 1) }},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var events []report.Event
			reqCtx := report.WithSubscriber(ctx, "test", func(_ context.Context, e report.Event) { events = append(events, e) })
			send := func(db record.DB) int {
				err := tc.run(db)
				if !errors.Is(err, tc.cause) {
					t.Fatalf("expected %v, got %v", tc.cause, err)
				}
				w := httptest.NewRecorder()
				r := httptest.NewRequestWithContext(reqCtx, "POST", "/", nil)
				switch tc.name {
				case "account":
					accountResult(w, r, err, "changed")
				case "direct":
					response, err := roomResponse(r, 0, err)
					if err == nil {
						err = web.Send(reqCtx, w, response)
					}
					if err != nil {
						web.Failure(w, r, err)
					}
				default:
					roomActionFailure(w, r, err)
				}
				return w.Code
			}
			if status := send(db); status != tc.status || len(events) != 0 {
				t.Fatalf("clean rollback status %d, reports %d", status, len(events))
			}
			if status := send(testdb.CancelRollback(t, db)); status != 500 || len(events) != 1 || events[0].Handled || !errors.Is(events[0].Err, tc.cause) || !errors.Is(events[0].Err, context.Canceled) {
				t.Fatalf("failed rollback status %d, reports %d", status, len(events))
			}
		})
	}
}

func TestTurboChangeRenderFailure(t *testing.T) {
	// Simulate a missing Turbo entry after the database write. A rendering
	// error must leave the caller free to send its normal failure page.
	views, err := web.LoadViews(files, timelineView)
	if err != nil {
		t.Fatal(err)
	}
	w := httptest.NewRecorder()
	w.Header().Set("Vary", "Origin")
	r := httptest.NewRequest("DELETE", "/rooms/1/messages/2", nil)
	r.Header.Set("Accept", web.TurboStream)
	err = web.Send(r.Context(), w, (&app{}).change(r, views.Snapshot(), 1, "remove", 2, chat.Message{}))
	if err == nil || w.Body.Len() != 0 || strings.Join(w.Header().Values("Vary"), ",") != "Origin" || w.Header().Get("Content-Type") != "" || w.Header().Get("Location") != "" {
		t.Fatal(err, w.Header(), w.Body)
	}
	roomActionFailure(w, r, err)
	if w.Code != 500 || strings.Contains(w.Body.String(), "turbo-stream") {
		t.Fatal(w.Code, w.Body)
	}
}
