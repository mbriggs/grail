package web

import (
	"bytes"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os/exec"
	"strings"
	"testing"

	"github.com/mbriggs/grail/internal/testcases"
)

// The same request runs through Campfire's two muxes and Journey.
// A missing pattern means no action for this verb, including 405s in Go.
var roomRoutes = []struct{ Method, Path, Pattern, Action string }{
	{"GET", "/rooms/opens/messages", "GET /rooms/{id}/messages", "messages#index"},
	{"HEAD", "/rooms/closeds/messages", "GET /rooms/{id}/messages", "messages#index"},
	{"POST", "/rooms/directs/messages", "POST /rooms/{id}/messages", "messages#create"},
	{"GET", "/rooms/opens/messages/edit", "GET /rooms/{id}/messages/{message}", "messages#show"},
	{"HEAD", "/rooms/closeds/messages/edit", "GET /rooms/{id}/messages/{message}", "messages#show"},
	{"GET", "/rooms/directs/messages/edit", "GET /rooms/{id}/messages/{message}", "messages#show"},
	{"PATCH", "/rooms/opens/involvement", "PATCH /rooms/{id}/involvement", "rooms/involvements#update"},
	{"PUT", "/rooms/closeds/involvement", "PUT /rooms/{id}/involvement", "rooms/involvements#update"},
	{"GET", "/rooms/opens/7/edit", "GET /rooms/opens/{id}/edit", "rooms/opens#edit"},
	{"GET", "/rooms/opens/new", "GET /rooms/opens/new", "rooms/opens#new"},
	{"GET", "/rooms/opens/7", "GET /rooms/opens/{id}", "rooms/opens#show"},
	{"PATCH", "/rooms/opens/messages", "PATCH /rooms/opens/{id}", "rooms/opens#update"},
	{"GET", "/rooms/opens/involvement", "GET /rooms/{id}/involvement", "rooms/involvements#show"},
	{"GET", "/rooms/opens/@43", "GET /rooms/{id}/{anchor}", "rooms#show"},
	{"HEAD", "/rooms/closeds/@43", "GET /rooms/{id}/{anchor}", "rooms#show"},
	{"GET", "/rooms/1/@43", "GET /rooms/{id}/{anchor}", "rooms#show"},
	{"GET", "/rooms/1/@%34%33", "GET /rooms/{id}/{anchor}", "rooms#show"},
	{"GET", "/rooms/1/not%2F@43", "", ""},
	{"GET", "/rooms/1/@", "", ""},
	{"GET", "/rooms/1/unknown", "", ""},
	{"POST", "/rooms/1/@43", "", ""},
}

func TestRoomPatterns(t *testing.T) {
	h := new(app).withRooms(http.NewServeMux())
	for _, tc := range roomRoutes {
		r := httptest.NewRequest(tc.Method, tc.Path, nil)
		h.ServeHTTP(httptest.NewRecorder(), r)
		if r.Pattern != tc.Pattern {
			t.Errorf("%s %s got %q, want %q", tc.Method, tc.Path, r.Pattern, tc.Pattern)
		}
	}
}

func TestRailsRoomPatterns(t *testing.T) {
	root := testcases.Reference(t, "GRAIL_RAILS_ROOT")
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
    get "@:message_id", to: "rooms#show", as: :at_message
  end
  namespace :rooms do
    resources :opens
    resources :closeds
    resources :directs
  end
end
JSON.parse(STDIN.read).each do |tc|
  request = ActionDispatch::Request.new(Rack::MockRequest.env_for(tc["Path"], method: tc["Method"]))
  action = ""
  routes.router.recognize(request) do |_, params|
    action = params.values_at(:controller, :action).join("#")
    break
  end
  abort "#{tc["Method"]} #{tc["Path"]} got #{action.inspect}, want #{tc["Action"].inspect}" unless action == tc["Action"]
end
`
	data, err := json.Marshal(roomRoutes)
	if err != nil {
		t.Fatal(err)
	}
	cmd := exec.CommandContext(t.Context(), "ruby", "-I"+root+"/actionview/lib", "-I"+root+"/activesupport/lib", "-I"+root+"/actionpack/lib", "-e", ruby)
	cmd.Stdin = bytes.NewReader(data)
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatal(err, strings.TrimSpace(string(out)))
	}
}
