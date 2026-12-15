package web_test

import (
	"bytes"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"grail/internal/testcases"
	"grail/web"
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
	{"DELETE", "/rooms/3/abc/messages/7/boosts/8", "messages/boosts/by_bots#destroy"},
}

func routeFixture(m *http.ServeMux) {
	r := web.NewRoutes(m)
	action := func(name string) http.HandlerFunc {
		return func(w http.ResponseWriter, r *http.Request) { fmt.Fprint(w, name) }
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
	botMessages := keyed.Resources("messages", "message_id", web.Actions{Create: action("messages/by_bots#create")})
	botMessages.Resources("boosts", "id", web.Actions{Destroy: action("messages/boosts/by_bots#destroy")})
	web.NewRoutes(fallback).Resources("rooms/opens", "id", web.Actions{Show: action("rooms/opens#show")})
	m.Handle("/rooms/", fallback)
	searches := r.Resources("searches", "id", web.Actions{})
	searches.Collection("DELETE", "clear", action("searches#clear"))
}

func TestResourceRoutes(t *testing.T) {
	runCase := testcases.Expect(t, 26)
	mux := http.NewServeMux()
	routeFixture(mux)
	for _, tc := range requests {
		runCase(tc.method+strings.ReplaceAll(tc.path, "/", "_"), func(t *testing.T) {
			w := httptest.NewRecorder()
			mux.ServeHTTP(w, httptest.NewRequest(tc.method, tc.path, nil))
			if w.Code != 200 || w.Body.String() != tc.action {
				t.Fatalf("got %d %s want %s", w.Code, w.Body, tc.action)
			}
		})
	}
	for path, status := range map[string]int{"/users/7/ban": 405, "/users/7/ban/1": 404, "/session": 405, "/searches": 404, "/account/imports/8/retry": 405} {
		w := httptest.NewRecorder()
		mux.ServeHTTP(w, httptest.NewRequest("GET", path, nil))
		if w.Code != status {
			t.Errorf("GET %s: got %d want %d", path, w.Code, status)
		}
	}
}

func TestResourcePaths(t *testing.T) {
	mux := http.NewServeMux()
	rooms := web.NewRoutes(mux).Resources("rooms", "room", web.Actions{})
	bot := rooms.Scope("{key}")
	messages := bot.Resources("messages", "message", web.Actions{})
	boosts := messages.Resource("boost", web.Actions{Show: func(w http.ResponseWriter, r *http.Request) {
		fmt.Fprint(w, r.PathValue("room"), " ", r.PathValue("key"), " ", r.PathValue("message"))
	}})
	path, err := boosts.Path("42", "a/b?x#%", "m 1")
	if err != nil || path != "/rooms/42/a%2Fb%3Fx%23%25/messages/m%201/boost" {
		t.Fatal(path, err)
	}
	w := httptest.NewRecorder()
	mux.ServeHTTP(w, httptest.NewRequest("GET", path, nil))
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
	messages.Member("GET", "preview", func(w http.ResponseWriter, r *http.Request) { w.WriteHeader(204) })
	w := httptest.NewRecorder()
	m.ServeHTTP(w, httptest.NewRequest("HEAD", "/rooms/2/messages/3/preview", nil))
	if w.Code != 204 {
		t.Fatal(w.Code)
	}
}

func TestRailsResourceRoutes(t *testing.T) {
	root := os.Getenv("GRAIL_RAILS_ROOT")
	if root == "" {
		t.Skip("set GRAIL_RAILS_ROOT for live Action Dispatch comparison")
	}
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
       resources :messages, controller: "messages/by_bots", only: :create do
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
	cmd := exec.CommandContext(t.Context(), "ruby", "-I"+filepath.Join(root, "actionpack/lib"), "-I"+filepath.Join(root, "activesupport/lib"), "-I"+filepath.Join(root, "actionview/lib"), "-e", ruby)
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

// Scaffolded controllers implement the full resource interface. Reuse the
// Rails fixture to check all seven actions, including both update verbs.
type messagesResource struct{ web.Paths }

func (messagesResource) Index(w http.ResponseWriter, _ *http.Request) {
	fmt.Fprint(w, "messages#index")
}
func (messagesResource) New(w http.ResponseWriter, _ *http.Request) { fmt.Fprint(w, "messages#new") }
func (messagesResource) Create(w http.ResponseWriter, _ *http.Request) {
	fmt.Fprint(w, "messages#create")
}
func (messagesResource) Show(w http.ResponseWriter, _ *http.Request) { fmt.Fprint(w, "messages#show") }
func (messagesResource) Edit(w http.ResponseWriter, _ *http.Request) { fmt.Fprint(w, "messages#edit") }
func (messagesResource) Update(w http.ResponseWriter, _ *http.Request) {
	fmt.Fprint(w, "messages#update")
}
func (messagesResource) Destroy(w http.ResponseWriter, _ *http.Request) {
	fmt.Fprint(w, "messages#destroy")
}

func TestResourceController(t *testing.T) {
	mux := http.NewServeMux()
	web.Resources(mux, messagesResource{Paths: "/rooms/{room_id}/messages"})
	for _, tc := range requests {
		if !strings.HasPrefix(tc.action, "messages#") {
			continue
		}
		w := httptest.NewRecorder()
		r := httptest.NewRequest(tc.method, tc.path, nil)
		mux.ServeHTTP(w, r)
		if w.Code != http.StatusOK || w.Body.String() != tc.action {
			t.Errorf("%s %s: got %d %q, want %s", tc.method, tc.path, w.Code, w.Body.String(), tc.action)
		}
		if r.PathValue("room_id") == "" || (strings.Contains(tc.path, "/messages/4") && r.PathValue("id") != "4") {
			t.Errorf("%s: room_id=%q id=%q", tc.path, r.PathValue("room_id"), r.PathValue("id"))
		}
	}
}
