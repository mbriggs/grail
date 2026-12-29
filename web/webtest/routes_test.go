package webtest_test

import (
	"context"
	"net/http"
	"slices"
	"testing"

	"github.com/mbriggs/grail/web"
	"github.com/mbriggs/grail/web/webtest"
)

func TestRoutes(t *testing.T) {
	answer := http.HandlerFunc(func(http.ResponseWriter, *http.Request) {})
	pages, api, public := http.NewServeMux(), http.NewServeMux(), http.NewServeMux()
	web.NewRoutes(pages).Resources("orders", "id", web.Actions{Index: answer, Show: answer})
	api.Handle("GET /api/orders", answer)
	public.Handle("/assets/", answer)
	app := web.App{API: api, Public: public, Health: true, Env: func(string) string { return "" },
		Wrap: func(next http.Handler) http.Handler { return next }}
	handler, err := app.Handler(pages)
	if err != nil {
		t.Fatal(err)
	}
	want := []string{"/assets/", "GET /api/orders", "GET /orders", "GET /orders/{id}", "GET /up", "GET /up.json"}
	if got := webtest.Routes(t, handler); !slices.Equal(got, want) {
		t.Errorf("got %q, want %q", got, want)
	}
	ready := func(context.Context) error { return nil }
	only, err := web.App{Public: public, Ready: ready, Env: app.Env}.Handler(nil)
	if err != nil {
		t.Fatal(err)
	}
	if got := webtest.Routes(t, only); !slices.Equal(got, []string{"/assets/", "GET /ready"}) {
		t.Errorf("got %q", got)
	}
	grouped, err := web.App{API: api, Env: app.Env}.Handler(web.NewRoutes(pages).Handler())
	if err != nil {
		t.Fatal(err)
	}
	if got := webtest.Routes(t, grouped); !slices.Equal(got, want[1:4]) {
		t.Errorf("got %q", got)
	}
	hidden, err := web.App{Env: app.Env}.Handler(answer)
	if err != nil {
		t.Fatal(err)
	}
	for name, h := range map[string]http.Handler{"wrapped": http.StripPrefix("/", handler), "not a mux": hidden} {
		func() {
			defer func() {
				if _, stopped := recover().(stoppedTest); !stopped {
					t.Errorf("%s: listed the routes of a handler that hides them", name)
				}
			}()
			webtest.Routes(stoppingTest{t}, h)
		}()
	}
}
