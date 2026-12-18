package web_test

import (
	"net/http"
	"net/http/httptest"
	"testing"

	campfire "github.com/mbriggs/grail/internal/campfirepg/web"
	"github.com/mbriggs/grail/web"
)

func TestRoomMethods(t *testing.T) {
	// Obtain a real form token so unsafe requests reach the router.
	var token string
	w := httptest.NewRecorder()
	web.FormProtection{SessionCookie: "session_token"}.Handler(http.HandlerFunc(func(_ http.ResponseWriter, r *http.Request) {
		token = web.Token(r)
	})).ServeHTTP(w, httptest.NewRequest("GET", "/", nil))
	cookie := w.Result().Cookies()[0]
	handler := campfire.Routes(nil)
	for _, path := range []string{"/rooms/1/@43", "/rooms/1/%4043", "/rooms/opens/new", "/rooms/1/messages", "/rooms/1/involvement"} {
		w := httptest.NewRecorder()
		handler.ServeHTTP(w, httptest.NewRequest("GET", path, nil))
		if w.Code != http.StatusFound || w.Header().Get("Location") != "/session/new" {
			t.Errorf("GET %s missed authenticated handler, got %d", path, w.Code)
		}
	}
	for _, tc := range []struct{ method, path, allow string }{
		{"POST", "/rooms/123", "DELETE, GET, HEAD"},
		{"PATCH", "/rooms/123", "DELETE, GET, HEAD"},
		{"PUT", "/rooms/123", "DELETE, GET, HEAD"},
		{"GET", "/rooms/1/read", "POST"},
		{"DELETE", "/rooms/1/messages", "GET, HEAD, POST"},
		{"OPTIONS", "/rooms/opens", "DELETE, GET, HEAD, POST"},
		{"OPTIONS", "/rooms/opens/1", "GET, HEAD, PATCH, PUT"},
		{"OPTIONS", "/rooms/1/@43", "GET, HEAD"},
		{"OPTIONS", "/rooms/opens/@43", "GET, HEAD, PATCH, PUT"},
		{"OPTIONS", "/rooms/1/not%2F@43", ""},
		{"GET", "/rooms/1/@", ""},
		{"GET", "/rooms/1/unknown", ""},
	} {
		r := httptest.NewRequest(tc.method, tc.path, nil)
		r.AddCookie(cookie)
		r.Header.Set("X-CSRF-Token", token)
		w := httptest.NewRecorder()
		handler.ServeHTTP(w, r)
		want := http.StatusMethodNotAllowed
		if tc.allow == "" {
			want = http.StatusNotFound
		}
		if w.Code != want || w.Header().Get("Allow") != tc.allow {
			t.Errorf("%s %s got %d Allow %q, want %d %q", tc.method, tc.path, w.Code, w.Header().Get("Allow"), want, tc.allow)
		}
	}
}
