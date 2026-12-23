package web

import (
	"bytes"
	"database/sql"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"slices"
	"strings"
	"testing"

	"github.com/mbriggs/grail/examples/campfire/internal/testapp"
	"github.com/mbriggs/grail/examples/campfire/web/controllers"
	"github.com/mbriggs/grail/internal/testcases"
	"github.com/mbriggs/grail/record/sqlite"
	"github.com/mbriggs/grail/web"
	"github.com/mbriggs/grail/web/webtest"
)

func roomRouter(t *testing.T, db *sql.DB) http.Handler {
	t.Helper()
	destination, err := web.NewEncryptedCookie[string]("sign_in_destination", make([]byte, 32))
	if err != nil {
		t.Fatal(err)
	}
	root, anchor, forms := (routes{}).browser(controllers.ApplicationController{DB: sqlite.Wrap(db), Destination: destination, Files: files}, http.NewServeMux())
	return root.Handler(anchor, forms)
}

func TestRoomPrecedence(t *testing.T) {
	t.Parallel()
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
			r := httptest.NewRequestWithContext(t.Context(), method, path, nil)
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
	r := httptest.NewRequestWithContext(t.Context(), "OPTIONS", "/rooms/opens/messages", nil)
	if got := client.Do(r, 405).Header().Get("Allow"); got != "DELETE, GET, HEAD, PATCH, POST, PUT" {
		t.Fatal(got)
	}
}

// The same cases run through Once's Journey router in testdata/grail_room_routes_test.rb.
func TestRoomPatterns(t *testing.T) {
	t.Parallel()
	checkRoomRoutes(t, roomRouteCases(t), nil)
}

func roomRouteCases(t *testing.T) []byte {
	t.Helper()
	data, err := os.ReadFile("../testdata/room-routes.txt")
	if err != nil {
		t.Fatal(err)
	}
	return data
}

func checkRoomRoutes(t *testing.T, data []byte, rails [][4]string) {
	t.Helper()
	// Write actions check the remote address before resuming a session.
	db := testapp.Database(t)
	app := roomRouter(t, db)
	run := testcases.Expect(t, 26)
	for i, line := range strings.Split(strings.TrimSpace(string(data)), "\n") {
		fields := strings.Fields(line)
		if len(fields) != 4 {
			t.Fatal(line)
		}
		method, path, want := fields[0], fields[1], fields[3]
		run(method+" "+path, func(t *testing.T) {
			req := httptest.NewRequestWithContext(t.Context(), method, path, nil)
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
			if rails != nil {
				if rails[i][0] != fields[2] {
					t.Fatalf("Rails action %q, want %q", rails[i][0], fields[2])
				}
				got := []string{req.PathValue("room"), req.PathValue("id"), req.PathValue("message")}
				if !slices.Equal(got, rails[i][1:]) {
					t.Errorf("room, id, message = %q, Rails %q", got, rails[i][1:])
				}
			}
		})
	}
}

func TestRoomMethods(t *testing.T) {
	t.Parallel()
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
		req := httptest.NewRequestWithContext(t.Context(), tc.method, tc.path, nil)
		if got := client.Do(req, 405).Header().Get("Allow"); got != tc.allow {
			t.Errorf("%s %s allowed %q, want %q", tc.method, tc.path, got, tc.allow)
		}
	}
}

// The Once integration test checks action names. Compare the actual
// captures here too, before numeric ID validation or a second decoding.
func TestRailsRoomCaptures(t *testing.T) {
	root := testcases.Reference(t, "GRAIL_RAILS_ROOT")
	data := roomRouteCases(t)
	const ruby = `
require "active_support"
require "action_dispatch"
require "action_controller"
require "json"
routes = ActionDispatch::Routing::RouteSet.new
routes.draw do
  resources :rooms do
    resources :messages
    scope module: "rooms" do
      resource :involvement, only: %i[show update]
    end
    get "@:message_id", to: "rooms#show"
  end
  namespace :rooms do
    resources :opens
    resources :closeds
    resources :directs
  end
end
puts JSON.generate(STDIN.each_line.map do |line|
  method, path = line.split
  req = ActionDispatch::Request.new(Rack::MockRequest.env_for(path, method: method))
  result = ["-", "", "", ""]
  routes.router.recognize(req) do |route, params|
    result = [params.values_at(:controller, :action).join("#"), *params.values_at(:room_id, :id, :message_id).map(&:to_s)]
    break
  end
  result
end)
`
	cmd := testcases.Ruby(t.Context(), "-I"+root+"/actionpack/lib", "-I"+root+"/activesupport/lib", "-I"+root+"/actionview/lib", "-e", ruby)
	cmd.Stdin = bytes.NewReader(data)
	var stderr strings.Builder
	cmd.Stderr = &stderr
	out, err := cmd.Output()
	if err != nil {
		t.Fatal(err, stderr.String())
	}
	var rails [][4]string
	lines := strings.Split(strings.TrimSpace(string(data)), "\n")
	if err := json.Unmarshal(out, &rails); err != nil || len(rails) != len(lines) {
		t.Fatal(err, string(out))
	}
	checkRoomRoutes(t, data, rails)
}
