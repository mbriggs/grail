package web_test

import (
	"bytes"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/mbriggs/grail/internal/testcases"
	"github.com/mbriggs/grail/web"
	"github.com/mbriggs/grail/web/webtest"
)

// The same requests run offline against ServeMux and against Journey when
// a Rails checkout is available. Keep the expected actions independent.
var requests = []struct{ method, path, action string }{
	{"GET", "/session/new", "sessions#new"},
	{"POST", "/session", "sessions#create"},
	{"DELETE", "/session", "sessions#destroy"},
	{"POST", "/session/password_resets", "sessions/password_resets#create"},
	{"GET", "/session/password_resets/token-123", "sessions/password_resets#show"},
	{"PUT", "/session/password_resets/token-123", "sessions/password_resets#update"},
	{"POST", "/users/7/ban", "users/bans#create"},
	{"DELETE", "/users/7/ban", "users/bans#destroy"},
	{"POST", "/account/imports/8/retry", "accounts/imports/retries#create"},
	{"GET", "/rooms/3/messages", "messages#index"},
	{"GET", "/rooms/3/messages/new", "messages#new"},
	{"POST", "/rooms/3/messages", "messages#create"},
	{"GET", "/rooms/3/messages/4", "messages#show"},
	{"GET", "/rooms/3/messages/4/edit", "messages#edit"},
	{"PATCH", "/rooms/3/messages/4", "messages#update"},
	{"PUT", "/rooms/3/messages/4", "messages#update"},
	{"DELETE", "/rooms/3/messages/4", "messages#destroy"},
	{"GET", "/rooms/opens/messages", "messages#index"},
	{"GET", "/rooms/opens/7", "rooms/opens#show"},
	{"GET", "/rooms/3/refresh", "rooms/refreshes#show"},
	{"GET", "/rooms/3/involvement", "rooms/involvements#show"},
	{"PATCH", "/rooms/3/involvement", "rooms/involvements#update"},
	{"POST", "/rooms/3/bot/messages", "messages/by_bots#create"},
	{"DELETE", "/searches/clear", "searches#clear"},
	{"POST", "/rooms/3/abc/messages", "messages/by_bots#create"},
	{"GET", "/rooms/3/abc/messages", "messages/by_bots#index"},
	{"GET", "/rooms/3/messages/messages", "messages#show"},
	{"HEAD", "/rooms/3/messages/messages", "messages#show"},
	{"POST", "/rooms/3/messages/messages", "messages/by_bots#create"},
	{"DELETE", "/rooms/3/abc/messages/7/boosts/8", "messages/boosts/by_bots#destroy"},
}

func routeFixture(t *testing.T, m *http.ServeMux) {
	r := web.NewRoutes(m)
	action := func(name string) http.HandlerFunc {
		return func(w http.ResponseWriter, r *http.Request) { testcases.WriteString(t, w, name) }
	}
	session := r.Resource("session", web.Actions{New: action("sessions#new"), Create: action("sessions#create"), Destroy: action("sessions#destroy")})
	session.Resources("password_resets", "token", web.Actions{Create: action("sessions/password_resets#create"), Show: action("sessions/password_resets#show"), Update: action("sessions/password_resets#update")})
	users := r.Resources("users", "user_id", web.Actions{})
	users.Resource("ban", web.Actions{Create: action("users/bans#create"), Destroy: action("users/bans#destroy")})
	imports := r.Resource("account", web.Actions{}).Resources("imports", "import_id", web.Actions{})
	imports.Resource("retry", web.Actions{Create: action("accounts/imports/retries#create")})
	rooms := r.Resources("rooms", "room_id", web.Actions{})
	rooms.Resources("messages", "id", web.Actions{
		Index: action("messages#index"), New: action("messages#new"), Create: action("messages#create"),
		Show: action("messages#show"), Edit: action("messages#edit"), Update: action("messages#update"), Destroy: action("messages#destroy"),
	})
	rooms.Resource("refresh", web.Actions{Show: action("rooms/refreshes#show")})
	rooms.Resource("involvement", web.Actions{Show: action("rooms/involvements#show"), Update: action("rooms/involvements#update")})
	rooms.Scope("bot").Resources("messages", "id", web.Actions{Create: action("messages/by_bots#create")})
	fallback := http.NewServeMux()
	keyed := web.NewRoutes(fallback).Scope("rooms/{room_id}/{bot_key}")
	botMessages := keyed.Resources("messages", "message_id", web.Actions{
		Index: action("messages/by_bots#index"), Create: action("messages/by_bots#create"),
	})
	botMessages.Resources("boosts", "id", web.Actions{Destroy: action("messages/boosts/by_bots#destroy")})
	web.NewRoutes(fallback).Resources("rooms/opens", "id", web.Actions{Show: action("rooms/opens#show")})
	m.Handle("/rooms/", fallback)
	searches := r.Resources("searches", "id", web.Actions{})
	searches.Collection("DELETE", "clear", action("searches#clear"))
}

func TestResourceRoutes(t *testing.T) {
	runCase := testcases.Expect(t, 30)
	mux := http.NewServeMux()
	routeFixture(t, mux)
	for _, tc := range requests {
		runCase(tc.method+strings.ReplaceAll(tc.path, "/", "_"), func(t *testing.T) {
			w := httptest.NewRecorder()
			r := httptest.NewRequestWithContext(t.Context(), tc.method, tc.path, nil)
			mux.ServeHTTP(w, r)
			if strings.HasPrefix(tc.action, "messages#") {
				room, _, _ := strings.Cut(strings.TrimPrefix(tc.path, "/rooms/"), "/")
				id := ""
				switch tc.action {
				case "messages#show", "messages#edit", "messages#update", "messages#destroy":
					id, _, _ = strings.Cut(strings.TrimPrefix(tc.path, "/rooms/"+room+"/messages/"), "/")
				}
				if r.PathValue("room_id") != room || r.PathValue("id") != id {
					t.Errorf("%s: room_id=%q id=%q", tc.path, r.PathValue("room_id"), r.PathValue("id"))
				}
			}
			if w.Code != 200 || w.Body.String() != tc.action {
				t.Fatalf("got %d %s want %s", w.Code, w.Body, tc.action)
			}
		})
	}
	for path, status := range map[string]int{"/users/7/ban": 405, "/users/7/ban/1": 404, "/session": 405, "/searches": 404, "/account/imports/8/retry": 405} {
		w := httptest.NewRecorder()
		mux.ServeHTTP(w, httptest.NewRequestWithContext(t.Context(), "GET", path, nil))
		if w.Code != status {
			t.Errorf("GET %s: got %d want %d", path, w.Code, status)
		}
	}
}

func TestResourceExposure(t *testing.T) {
	mux := http.NewServeMux()
	routes := web.NewRoutes(mux)
	show := func(w http.ResponseWriter, r *http.Request) {
		testcases.WriteString(t, w, r.PathValue("id"))
	}
	write := func(w http.ResponseWriter, r *http.Request) { w.WriteHeader(http.StatusNoContent) }
	all := web.Actions{Show: show, Create: write, Update: write, Destroy: write}
	routes.Scope("staff").Resources("products", "id", all)
	routes.Resources("products", "id", web.Actions{Show: all.Show})

	for _, prefix := range []string{"", "/staff"} {
		for _, method := range []string{"GET", "PATCH", "PUT", "DELETE", "POST"} {
			path, want := prefix+"/products/42", http.StatusMethodNotAllowed
			if method == "POST" {
				path, want = prefix+"/products", http.StatusNotFound
			}
			if method == "GET" {
				want = http.StatusOK
			} else if prefix == "/staff" {
				want = http.StatusNoContent
			}
			w := httptest.NewRecorder()
			mux.ServeHTTP(w, httptest.NewRequestWithContext(t.Context(), method, path, nil))
			if w.Code != want || (method == "GET" && w.Body.String() != "42") {
				t.Errorf("%s %s returned %d %q, want %d", method, path, w.Code, w.Body.String(), want)
			}
		}
	}
}

func TestResourcePaths(t *testing.T) {
	links := web.Paths("/products")
	if got := links.Nested(42, "subscribers").Edit(7); got != "/products/42/subscribers/7/edit" {
		t.Fatal(got)
	}
	for _, part := range []string{"", ".", "..", "a/b", "{name}", "a?b", "%2f"} {
		t.Run(part, func(t *testing.T) {
			defer func() {
				if recover() == nil {
					t.Fatal("accepted invalid nested resource")
				}
			}()
			links.Nested(1, part)
		})
	}
	if links.New() != "/products/new" || links.Show(42) != "/products/42" || links.Edit(42) != "/products/42/edit" {
		t.Fatal("unexpected product links")
	}
	mux := http.NewServeMux()
	rooms := web.NewRoutes(mux).Resources("rooms", "room", web.Actions{})
	bot := rooms.Scope("{key}")
	messages := bot.Resources("messages", "message", web.Actions{})
	boosts := messages.Resource("boost", web.Actions{Show: func(w http.ResponseWriter, r *http.Request) {
		testcases.WriteString(t, w, fmt.Sprint(r.PathValue("room"), " ", r.PathValue("key"), " ", r.PathValue("message")))
	}})
	path, err := boosts.Path("42", "a/b?x#%", "m 1")
	if err != nil || path != "/rooms/42/a%2Fb%3Fx%23%25/messages/m%201/boost" {
		t.Fatal(path, err)
	}
	w := httptest.NewRecorder()
	mux.ServeHTTP(w, httptest.NewRequestWithContext(t.Context(), "GET", path, nil))
	if w.Body.String() != "42 a/b?x#% m 1" {
		t.Fatal(w.Body)
	}
	for _, values := range [][]string{nil, {"a", "b"}, {"."}, {".."}, {""}} {
		if _, err := rooms.Path(values...); err == nil {
			t.Error(values)
		}
	}
}

func TestResourceDeclarations(t *testing.T) {
	runCase := testcases.Expect(t, 6)
	r := web.NewRoutes(http.NewServeMux())
	rooms := r.Resources("rooms", "id", web.Actions{})
	for name, declare := range map[string]func(){
		"index on singleton": func() { r.Resource("ban", web.Actions{Index: http.NotFound}) },
		"reused id":          func() { rooms.Resources("messages", "id", web.Actions{}) },
		"empty param":        func() { r.Resources("users", "", web.Actions{}) },
		"catch all":          func() { r.Scope("{path...}") },
		"leading slash":      func() { r.Scope("/account") },
		"dot":                func() { r.Scope("a/../b") },
	} {
		runCase(name, func(t *testing.T) {
			defer func() {
				if recover() == nil {
					t.Fatal("accepted invalid declaration")
				}
			}()
			declare()
		})
	}
}

func TestResourceHelpers(t *testing.T) {
	m := http.NewServeMux()
	r := web.NewRoutes(m)
	messages := r.Scope("rooms/{room}").Resources("messages", "id", web.Actions{})
	check := func(want string) func(string, error) {
		return func(path string, err error) {
			t.Helper()
			if path != want || err != nil {
				t.Fatal(path, err)
			}
		}
	}
	check("/")(r.Path())
	check("/rooms/2/messages")(messages.CollectionPath("2"))
	check("/rooms/2/messages/new")(messages.NewPath("2"))
	check("/rooms/2/messages/3/edit")(messages.EditPath("2", "3"))
	collection, err := messages.CollectionPath("a/b")
	if err != nil {
		t.Fatal(err)
	}
	links := web.Paths(collection)
	check(links.New())(messages.NewPath("a/b"))
	check(links.Show(42))(messages.Path("a/b", "42"))
	check(links.Edit(42))(messages.EditPath("a/b", "42"))
	if form := web.NewForm[struct{}]("message", links, 42, nil); form.Action != "/rooms/a%2Fb/messages/42" {
		t.Fatal(form.Action)
	}
	messages.Member("GET", "preview", func(w http.ResponseWriter, r *http.Request) { w.WriteHeader(204) })
	w := httptest.NewRecorder()
	m.ServeHTTP(w, httptest.NewRequestWithContext(t.Context(), "HEAD", "/rooms/2/messages/3/preview", nil))
	if w.Code != 204 {
		t.Fatal(w.Code)
	}
}

func TestRailsResourceRoutes(t *testing.T) {
	root := testcases.Reference(t, "GRAIL_RAILS_ROOT")
	if _, err := os.Stat(filepath.Join(root, "actionpack/lib/action_dispatch.rb")); err != nil {
		t.Fatal(err)
	}
	const ruby = `
require "active_support"
require "action_dispatch"
require "action_controller"
require "json"
routes = ActionDispatch::Routing::RouteSet.new
routes.draw do
 resource :session, only: [:new, :create, :destroy] do
   scope module: "sessions" do
     resources :password_resets, param: :token, only: [:create, :show, :update]
   end
 end
 resources :users, only: [] do
   scope module: "users" do
     resource :ban, only: [:create, :destroy]
   end
 end
 resource :account, only: [] do
   resources :imports, only: [] do
     scope module: "accounts/imports" do
       resource :retry, only: :create
     end
   end
 end
 resources :rooms, only: [] do
   resources :messages
   scope module: "rooms" do
     resource :refresh, only: :show
     resource :involvement, only: [:show, :update]
   end
   nested do
     scope path: "bot", as: :bot_api do
       resources :messages, controller: "messages/by_bots", only: :create
     end
     scope path: ":bot_key", as: :bot do
       resources :messages, controller: "messages/by_bots", only: %i[index create] do
         resources :boosts, controller: "messages/boosts/by_bots", only: :destroy
       end
     end
   end
 end
 namespace :rooms do
   resources :opens, only: :show
 end
 resources :searches, only: [] do
   delete :clear, on: :collection
 end
end
puts JSON.generate(JSON.parse(STDIN.read).map do |method,path|
 req = ActionDispatch::Request.new(Rack::MockRequest.env_for(path, method: method))
 routes.router.recognize(req) { |route,params| break params.values_at(:controller,:action).join("#") }
end)
`
	var input [][2]string
	for _, tc := range requests {
		input = append(input, [2]string{tc.method, tc.path})
	}
	data, err := json.Marshal(input)
	if err != nil {
		t.Fatal(err)
	}
	cmd := testcases.Ruby(t.Context(), "-I"+filepath.Join(root, "actionpack/lib"), "-I"+filepath.Join(root, "activesupport/lib"), "-I"+filepath.Join(root, "actionview/lib"), "-e", ruby)
	cmd.Stdin = bytes.NewReader(data)
	var stderr strings.Builder
	cmd.Stderr = &stderr
	output, err := cmd.Output()
	if err != nil {
		t.Fatal(err, stderr.String())
	}
	var actions []string
	if err := json.Unmarshal(output, &actions); err != nil || len(actions) != len(requests) {
		t.Fatal(err, string(output))
	}
	for i, tc := range requests {
		if actions[i] != tc.action {
			t.Errorf("%s %s: Rails got %s want %s", tc.method, tc.path, actions[i], tc.action)
		}
	}
}

func TestOrderedRoutes(t *testing.T) {
	first, second, third := http.NewServeMux(), http.NewServeMux(), http.NewServeMux()
	var calls int
	handle := func(w http.ResponseWriter, r *http.Request) {
		calls++
		w.Header().Set("Match", r.Pattern+" "+r.PathValue("id"))
		w.WriteHeader(404)
	}
	first.HandleFunc("GET /{id}/edit", handle)
	second.HandleFunc("GET /drafts/{id}", handle)
	second.HandleFunc("PROPFIND /drafts/{id}", handle)
	third.HandleFunc("DELETE /drafts/edit", handle)
	app := web.OrderedRoutes(web.NewRoutes(first), web.NewRoutes(second), web.NewRoutes(third))
	for _, tc := range []struct {
		method, path           string
		match, allow, location string
		status                 int
	}{
		{method: "GET", path: "/drafts/edit", status: 404, match: "GET /{id}/edit drafts", allow: "", location: ""},
		{method: "HEAD", path: "/drafts/edit", status: 404, match: "GET /{id}/edit drafts", allow: "", location: ""},
		{method: "GET", path: "/drafts/a%2Fb", status: 404, match: "GET /drafts/{id} a/b", allow: "", location: ""},
		{method: "PROPFIND", path: "/drafts/edit", status: 404, match: "PROPFIND /drafts/{id} edit", allow: "", location: ""},
		{method: "OPTIONS", path: "/drafts/edit", status: 405, match: "", allow: "DELETE, GET, HEAD, PROPFIND", location: ""},
		{method: "GET", path: "/missing", status: 404, match: "", allow: "", location: ""},
		{method: "GET", path: "/a/../missing?q=1", status: 307, match: "", allow: "", location: "/missing?q=1"},
	} {
		calls = 0
		w := httptest.NewRecorder()
		app.ServeHTTP(w, httptest.NewRequestWithContext(t.Context(), tc.method, tc.path, nil))
		wantCalls := 0
		if tc.match != "" {
			wantCalls = 1
		}
		if calls != wantCalls || w.Code != tc.status || w.Header().Get("Match") != tc.match || w.Header().Get("Allow") != tc.allow || w.Header().Get("Location") != tc.location {
			t.Errorf("%s %s: %d calls, status %d, headers %v", tc.method, tc.path, calls, w.Code, w.Header())
		}
	}
}

func TestRouteGroupProtection(t *testing.T) {
	shop, api := http.NewServeMux(), http.NewServeMux()
	shop.HandleFunc("GET /products/{id}", func(w http.ResponseWriter, r *http.Request) {
		testcases.WriteString(t, w, fmt.Sprintf(`<form><input type="hidden" name="authenticity_token" value="%s"></form>`, web.Token(r)))
	})
	shop.HandleFunc("POST /products/{id}", func(w http.ResponseWriter, r *http.Request) { w.WriteHeader(204) })
	api.HandleFunc("POST /{merchant}/sync", func(w http.ResponseWriter, r *http.Request) { w.WriteHeader(201) })
	api.HandleFunc("DELETE /{merchant}/sync", func(w http.ResponseWriter, r *http.Request) { w.WriteHeader(202) })
	shop.HandleFunc("OPTIONS /products/preview", func(w http.ResponseWriter, r *http.Request) { w.WriteHeader(204) })
	protect := func(next http.Handler) http.Handler {
		return web.FormProtection{}.Handler(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			w.Header().Set("Browser", "yes")
			next.ServeHTTP(w, r)
		}))
	}
	app := web.BrowserRoutes(protect, web.NewRoutes(api), web.NewRoutes(http.NewServeMux()), web.NewRoutes(shop))
	c := webtest.New(t, app, "https://shop.example")
	c.Post("/products/sync", nil, 403)
	if w := c.Post("/orders/sync", nil, 201); w.Header().Get("Browser") != "" {
		t.Fatal("API entered browser middleware")
	}
	if w := c.Do(httptest.NewRequestWithContext(t.Context(), "OPTIONS", "/products/preview", nil), 204); w.Header().Get("Browser") != "yes" {
		t.Fatal("explicit OPTIONS skipped browser middleware")
	}
	if w := c.Do(httptest.NewRequestWithContext(t.Context(), "OPTIONS", "/products/sync", nil), 405); w.Header().Get("Allow") != "DELETE, GET, HEAD, POST" {
		t.Fatal(w.Header())
	}
	token := c.GetToken("/products/sync")
	c.Post("/products/sync", url.Values{"authenticity_token": {token}}, 204)
	c.Post("/products/sync", url.Values{"authenticity_token": {token}, "_method": {"DELETE"}}, 405)
	c.Do(httptest.NewRequestWithContext(t.Context(), "DELETE", "/products/sync", nil), 202)
}

func TestPrefixedMember(t *testing.T) {
	rooms := web.NewRoutes(http.NewServeMux()).Scope("rooms/{room}")
	show := func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Message", r.PathValue("message"))
	}
	for _, bad := range []string{"{message}", "@{}", "@{room}", "@{id}/more", "@{id", "@{id}{more}"} {
		t.Run(bad, func(t *testing.T) {
			defer func() {
				if recover() == nil {
					t.Errorf("accepted %q", bad)
				}
			}()
			rooms.PrefixedMember("GET", bad, show)
		})
	}
	app := web.OrderedRoutes(rooms.PrefixedMember("GET", "@{message}", show), rooms.PrefixedMember("PATCH", "@{message}", show))
	for _, tc := range []struct {
		method, suffix string
		message, allow string
		status         int
	}{
		{method: "GET", suffix: "@", status: 404, message: "", allow: ""},
		{method: "GET", suffix: "%4043", status: 200, message: "43", allow: ""},
		{method: "PATCH", suffix: "@a%2Fb", status: 200, message: "a/b", allow: ""},
		{method: "POST", suffix: "@43", status: 405, message: "", allow: "GET, HEAD, PATCH"},
		{method: "POST", suffix: "43", status: 404, message: "", allow: ""},
	} {
		w := httptest.NewRecorder()
		app.ServeHTTP(w, httptest.NewRequestWithContext(t.Context(), tc.method, "/rooms/1/"+tc.suffix, nil))
		if w.Code != tc.status || w.Header().Get("Message") != tc.message || w.Header().Get("Allow") != tc.allow {
			t.Errorf("%s %s: %d %v", tc.method, tc.suffix, w.Code, w.Header())
		}
	}
}
