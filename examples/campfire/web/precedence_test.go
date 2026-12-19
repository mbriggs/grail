package web

import (
	"database/sql"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"testing"

	"github.com/mbriggs/grail/internal/testcases"
	"github.com/mbriggs/grail/testdb"
	"github.com/mbriggs/grail/web"
	"github.com/mbriggs/grail/web/webtest"
)

func roomRouter(t *testing.T, db *sql.DB) http.Handler {
	t.Helper()
	destination, err := web.NewEncryptedCookie[string]("sign_in_destination", make([]byte, 32))
	if err != nil {
		t.Fatal(err)
	}
	return web.OrderedRoutes(routes{}.register(ApplicationController{DB: db, destination: destination}, http.NewServeMux(), http.NewServeMux()))
}

func TestRoomPrecedence(t *testing.T) {
	app := roomRouter(t, nil)
	client := webtest.New(t, app, "http://campfire.example")
	for path, want := range map[string]string{
		"/rooms/opens/@43":           "GET /rooms/{room}/{message}",
		"/rooms/1/@%34%33":           "GET /rooms/{room}/{message}",
		"/rooms/opens/messages":      "GET /rooms/{room}/messages",
		"/rooms/opens/messages/edit": "GET /rooms/{room}/messages/{id}",
		"/rooms/opens/1":             "GET /rooms/opens/{id}",
		"/rooms/1/messages":          "GET /rooms/{room}/messages",
	} {
		for _, method := range []string{"GET", "HEAD"} {
			r := httptest.NewRequest(method, path, nil)
			client.Do(r, 302)
			if path == "/rooms/opens/messages/edit" && (r.PathValue("room") != "opens" || r.PathValue("id") != "edit") {
				t.Fatal("lost path captures")
			}
			if want == "GET /rooms/{room}/{message}" && r.PathValue("message") != "43" {
				t.Fatal("lost anchor", r.PathValue("message"))
			}
			if r.Pattern != want {
				t.Fatalf("%s %s: %q want %s", method, path, r.Pattern, want)
			}
		}
	}
	client.Get("/nowhere", 404)
	client.Get("/rooms/1/@", 404)
	client.Get("/rooms/1/not%2F@43", 404)
	r := httptest.NewRequest("OPTIONS", "/rooms/opens/messages", nil)
	if got := client.Do(r, 405).Header().Get("Allow"); got != "DELETE, GET, HEAD, PATCH, POST, PUT" {
		t.Fatal(got)
	}
}

// The same cases run through Once's Journey router in testdata/grail_room_routes_test.rb.
func TestRoomPatterns(t *testing.T) {
	data, err := os.ReadFile("../testdata/room-routes.txt")
	if err != nil {
		t.Fatal(err)
	}
	// Write actions check the remote address before resuming a session.
	db := testdb.SQLite(t, os.DirFS("../db/migrate"))
	app := roomRouter(t, db)
	run := testcases.Expect(t, 21)
	for line := range strings.Lines(string(data)) {
		fields := strings.Fields(line)
		if len(fields) != 4 {
			t.Fatal(line)
		}
		method, path, want := fields[0], fields[1], fields[3]
		run(method+" "+path, func(t *testing.T) {
			req := httptest.NewRequest(method, path, nil)
			w := httptest.NewRecorder()
			app.ServeHTTP(w, req)
			status := 303
			if method == "GET" || method == "HEAD" {
				status = 302
			}
			if want == "-" {
				want = ""
				status = 404
				if method == "POST" {
					status = 405
				}
			} else {
				want = method + " " + want
				if method == "HEAD" {
					want = "GET " + fields[3]
				}
			}
			if req.Pattern != want || w.Code != status {
				t.Fatalf("got %q (%d), want %q (%d)", req.Pattern, w.Code, want, status)
			}
		})
	}
}

func TestRoomMethods(t *testing.T) {
	app := roomRouter(t, nil)
	client := webtest.New(t, app, "http://campfire.example")
	for _, tc := range []struct{ method, path, allow string }{
		{"POST", "/rooms/123", "DELETE, GET, HEAD"},
		{"PATCH", "/rooms/123", "DELETE, GET, HEAD"},
		{"PUT", "/rooms/123", "DELETE, GET, HEAD"},
		{"DELETE", "/rooms/1/messages", "GET, HEAD, POST"},
		{"OPTIONS", "/rooms/opens", "DELETE, GET, HEAD, POST"},
		{"OPTIONS", "/rooms/opens/1", "DELETE, GET, HEAD, PATCH, PUT"},
		{"OPTIONS", "/rooms/1/@43", "GET, HEAD"},
		{"OPTIONS", "/rooms/opens/@43", "DELETE, GET, HEAD, PATCH, PUT"},
	} {
		req := httptest.NewRequest(tc.method, tc.path, nil)
		if got := client.Do(req, 405).Header().Get("Allow"); got != tc.allow {
			t.Errorf("%s %s allowed %q, want %q", tc.method, tc.path, got, tc.allow)
		}
	}
}
