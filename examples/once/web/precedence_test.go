package web

import (
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/mbriggs/grail/examples/once/domain"
	"github.com/mbriggs/grail/web/webtest"
)

func TestRoomPrecedence(t *testing.T) {
	app := http.NewServeMux()
	routes(app, ApplicationController{}, nil, domain.Passwords{})
	client := webtest.New(t, app, "http://campfire.example")
	for path, want := range map[string]string{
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
			if r.Pattern != want {
				t.Fatalf("%s %s: %q want %s", method, path, r.Pattern, want)
			}
		}
	}
	client.Get("/nowhere", 404)
	r := httptest.NewRequest("OPTIONS", "/rooms/opens/messages", nil)
	if got := client.Do(r, 405).Header().Get("Allow"); got != "GET, HEAD, PATCH, POST, PUT" {
		t.Fatal(got)
	}
}
