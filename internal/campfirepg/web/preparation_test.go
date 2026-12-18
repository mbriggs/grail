package web

import (
	"net/http"
	"net/http/httptest"
	"os"
	"slices"
	"strings"
	"testing"

	"github.com/mbriggs/grail/internal/campfirepg/chat"
	"github.com/mbriggs/grail/internal/testdb"
)

// Exercise the same request boundary when moving actions to controllers.
// Parsing a pair of IDs cannot grant permission to load the message.
func TestMessagePreparation(t *testing.T) {
	t.Parallel()
	ctx := t.Context()
	db := testdb.Postgres(t, os.DirFS("../db/migrate"))
	a := &app{db: db, invitations: chat.Invitations{DB: db, MailDisabled: true}}
	token, err := chat.FirstRun(ctx, db, chat.Registration{Name: "Ada", EmailAddress: "ada@example.org", Password: "test-password"}, chat.Device{IP: "127.0.0.1"})
	if err != nil {
		t.Fatal(err)
	}
	account, err := chat.Accounts.Find(ctx, db, 1)
	if err != nil {
		t.Fatal(err)
	}
	other, err := a.invitations.Join(ctx, account.JoinCode, "", chat.Registration{Name: "Bea", EmailAddress: "bea@example.org", Password: "test-password"}, chat.Device{IP: "127.0.0.1"})
	if err != nil {
		t.Fatal(err)
	}
	_, err = db.Exec(ctx, "INSERT INTO messages(id, room_id, creator_id, body) OVERRIDING SYSTEM VALUE VALUES (39, 1, 1, 'private')")
	if err != nil {
		t.Fatal(err)
	}

	routes := Routes(db)
	for _, tc := range []struct {
		name, session, room, message string
		status                       int
		viewer                       int64
	}{
		{"anonymous", "", "bad", "bad", 302, 0},
		{"invalid", "invalid", "bad", "bad", 302, 0},
		{"room", token, "0", "39", 404, 0},
		{"message", token, "1", "-1", 404, 0},
		{"wrong room", token, "2", "39", 404, 1},
		{"wrong message", token, "1", "38", 404, 1},
		{"denied", other, "1", "39", 403, 2},
		{"allowed", token, "1", "39", 200, 1},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var calls int
			handler := a.onMessage(func(w http.ResponseWriter, r *http.Request, q messageRequest) error {
				calls++
				if q.user.ID != tc.viewer {
					t.Fatalf("viewer %d, want %d", q.user.ID, tc.viewer)
				}
				return nil
			})
			r := httptest.NewRequestWithContext(ctx, "GET", "/rooms/"+tc.room+"/messages/"+tc.message+"/edit", nil)
			r.AddCookie(&http.Cookie{Name: "grail_csrf", Value: strings.Repeat("A", 43)})
			if tc.session != "" {
				r.AddCookie(&http.Cookie{Name: "session_token", Value: tc.session})
			}
			w := httptest.NewRecorder()
			routes.ServeHTTP(w, r)
			location := ""
			if tc.status == 302 {
				location = "/session/new"
			}
			if w.Code != tc.status || w.Header().Get("Location") != location {
				t.Fatalf("got %d %q, want %d %q", w.Code, w.Header().Get("Location"), tc.status, location)
			}
			if strings.Contains(w.Body.String(), "private") != (tc.status == 200) {
				t.Error("unexpected message visibility")
			}
			var cleared []string
			for _, c := range w.Result().Cookies() {
				if c.MaxAge >= 0 || c.Value != "" {
					t.Fatalf("unexpected cookie %s", c.Name)
				}
				cleared = append(cleared, c.Name)
			}
			var want []string
			if tc.name == "invalid" {
				want = []string{"grail_csrf", "session_token"}
			}
			slices.Sort(cleared)
			if !slices.Equal(cleared, want) {
				t.Errorf("cleared %v, want %v", cleared, want)
			}
			// A 404 can come from either an ID guard or the scoped lookup.
			// Observe entry separately from the public route's response.
			r.SetPathValue("id", tc.room)
			r.SetPathValue("message", tc.message)
			handler.ServeHTTP(httptest.NewRecorder(), r)
			wantCalls := 0
			if tc.viewer != 0 {
				wantCalls = 1
			}
			if calls != wantCalls {
				t.Errorf("edit entered %d times, want %d", calls, wantCalls)
			}
		})
	}
	// A signed-in visitor must leave before looking up even an invalid invite.
	r := httptest.NewRequestWithContext(ctx, "GET", "/join/invalid", nil)
	r.SetPathValue("code", "invalid")
	r.AddCookie(&http.Cookie{Name: "session_token", Value: token})
	w := httptest.NewRecorder()
	a.guest(func(http.ResponseWriter, *http.Request, chat.Account) { t.Fatal("guest action ran") })(w, r)
	if w.Code != 302 || w.Header().Get("Location") != "/" || w.Header().Get("Referrer-Policy") != "no-referrer" {
		t.Fatalf("guest guard: %d %v", w.Code, w.Header())
	}
}
