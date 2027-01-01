package webtest_test

import (
	"context"
	"fmt"
	"io"
	"net/http"
	"slices"
	"strings"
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

func TestAssertFormRoutes(t *testing.T) {
	body := ""
	answer := http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) { _, _ = io.WriteString(w, body) })
	mux, public, api := http.NewServeMux(), http.NewServeMux(), http.NewServeMux()
	api.Handle("DELETE /api/orders/{id}", answer)
	api.Handle("POST /orders", answer)
	api.Handle("POST /api/orders", answer)
	public.Handle("POST /hook", answer)
	routes := web.NewRoutes(mux).Resources("orders", "id", web.Actions{Index: answer, Show: answer, Create: answer, Destroy: answer})
	public.Handle("/files/", answer)
	handler, err := web.App{Public: public, API: api, Env: func(string) string { return "" }}.Handler(
		routes.Handler(routes.PrefixedMember("POST", "@{line}", answer)))
	if err != nil {
		t.Fatal(err)
	}
	good := `<form method="post" action="/orders"><button>Add</button></form>
<form action="/orders"><button>Search</button></form>
<form method="post" action="/orders/3"><input type="hidden" name="_method" value="delete"></form>
<form method="post" action="/orders/3/@7"></form>
<form method="post"><button formaction="/orders">Copy</button></form>
<form method="post"><button formmethod="dialog">Close</button><button formaction="/orders" disabled>Copy</button></form>
<form method="dialog"><button>Close</button></form>
<form method="post" action="/files"></form>
<form method="post" action="/hook"><input type="hidden" name="_method" value="delete"></form>
<form method="post" action="https://pay.example/charge"></form>
<template><form method="post" action="/template"></form></template>`
	for form, want := range map[string]string{
		`<form method="post" action="/orders"><input type="hidden" name="_method" value="delete"></form>`:     "DELETE /orders",
		`<form method="post" action="/api/orders"><input type="hidden" name="_method" value="delete"></form>`: "",
		"": "",
		`<form method="post" action="/order"></form><form method="post" action="/order"></form>`:                "POST /order",
		`<form method="post" action="/orders/3"></form>`:                                                        "POST /orders/3",
		`<form action="/orders/3?_method=delete"><input name="_method" value="delete"></form>`:                  "",
		`<form method="post" action="/orders/3/@"></form>`:                                                      "POST /orders/3/@",
		`<form method="post" action="/orders"><button formaction="/copy">Copy</button></form>`:                  "POST /copy",
		`<form method="post" action="/missing"><button formaction="/orders">Copy</button></form>`:               "POST /missing",
		`<form method="post" action="/api/orders/3"><input type="hidden" name="_method" value="delete"></form>`: "DELETE /api/orders/3",
		`<form method="post" action="/orders"><input type="hidden" name="_method" value="get"></form>`:          "GET /orders",
		`<form method="post" action="https://shop.example"></form>`:                                             "POST /",
		`<form method="post" action="/orders/a%2Fb"></form>`:                                                    "POST /orders/a%2Fb",
	} {
		body = good + form
		got := &quietTest{TB: t}
		s := webtest.New(got, handler, "https://shop.example")
		s.AssertFormRoutes(s.Get("/orders/1?tab=lines", 200))
		if want != "" {
			want = "a form on /orders/1?tab=lines goes to " + want + ", which isn't a route"
		}
		if strings.Join(got.errors, "\n") != want {
			t.Errorf("%s: got %q, want %q", form, got.errors, want)
		}
	}
}

func TestAssertRoutes(t *testing.T) {
	t.Parallel()
	for link, want := range map[string]string{
		"":                                                     "",
		`<a href="/orders">List</a>`:                           "",
		`<a href="?page=2">Next</a>`:                           "",
		`<a href="">Here</a>`:                                  "",
		`<a href="#lines">Lines</a>`:                           "",
		`<a href="/files/a.pdf">File</a>`:                      "",
		`<a href="/up">Up</a>`:                                 "",
		`<a href="/ready">Ready</a>`:                           "",
		`<a name="x">Anchor</a>`:                               "",
		`<a href="mailto:a@b.example">`:                        "",
		`<a href="https://other.example">`:                     "",
		`<a href="//other.example/x">`:                         "",
		`<template><a href="/x"></a></template>`:               "",
		`<a href="/orders/3" data-turbo-method="delete">`:      "",
		`<a href="/orders/3" data-turbo-method="patch">`:       "link PATCH /orders/3",
		`<a href="/order">One</a><a href="/order?a=b">Two</a>`: "link GET /order",
		`<a href="/api/orders/3" data-turbo-method="delete">`:  "link DELETE /api/orders/3",
		`<div data-turbo="false"><a href="/api/orders/3" data-turbo-method="delete"></div>`: "link GET /api/orders/3",
		`<div data-turbo="false"><a href="/orders/3" data-turbo-method="patch"></div>`:      "",
		`<a href="https://SHOP.example:443/missing">`:                                       "link GET /missing",
		`<a href="data:text/html,x">`:                                                       "link data:text/html,x",
		`<form action="javascript:alert(1)"><button>Go</button></form>`:                     "form javascript:alert(1)",
		`<form><button formaction="javascript:alert(1)">Go</button></form>`:                 "form javascript:alert(1)",
		// A relative address starts at /orders/, and /orders/{id} takes any name.
		`<a href="lines">Lines</a>`:                   "",
		`<a href="https://shop.example">Home</a>`:     "link GET /",
		`<map><area href="/nowhere"></map>`:           "link GET /nowhere",
		`<a href=" javascript:alert(1)">Go</a>`:       "link javascript:alert(1)",
		`<a href="https://[">Broken</a>`:              "link https://[",
		`<form method="post" action="/order"></form>`: "form POST /order",
	} {
		answer := http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) { _, _ = io.WriteString(w, link) })
		mux, public := http.NewServeMux(), http.NewServeMux()
		web.NewRoutes(mux).Resources("orders", "id", web.Actions{Index: answer, Show: answer, Destroy: answer})
		public.Handle("/files/", answer)
		api := http.NewServeMux()
		api.Handle("DELETE /api/orders/{id}", answer)
		handler, err := web.App{Public: public, API: api, Health: true, Ready: func(context.Context) error { return nil }, Env: func(string) string { return "" }}.Handler(mux)
		if err != nil {
			t.Fatal(err)
		}
		got := &quietTest{TB: t}
		s := webtest.New(got, handler, "https://shop.example")
		s.AssertRoutes(s.Get("/orders/1?tab=lines", 200))
		if kind, to, ok := strings.Cut(want, " "); ok {
			want = "a " + kind + " on /orders/1?tab=lines goes to " + to + ", which isn't a route"
		}
		if strings.Join(got.errors, "\n") != want {
			t.Errorf("%s: got %q, want %q", link, got.errors, want)
		}
	}
}

// A rejected form is the answer to a POST, and its address may have no page.
func TestAssertRoutesAfterPost(t *testing.T) {
	t.Parallel()
	answer := http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) { _, _ = io.WriteString(w, `<a href="#errors">Errors</a>`) })
	public := http.NewServeMux()
	public.Handle("POST /imports", answer)
	handler, err := web.App{Public: public, Env: func(string) string { return "" }}.Handler(http.NewServeMux())
	if err != nil {
		t.Fatal(err)
	}
	got := &quietTest{TB: t}
	s := webtest.New(got, handler, "https://shop.example")
	s.AssertRoutes(s.Post("/imports", nil, 200))
	if len(got.errors) > 0 {
		t.Error(got.errors)
	}
}

type quietTest struct {
	testing.TB
	errors []string
}

func (q *quietTest) Errorf(format string, args ...any) {
	q.errors = append(q.errors, fmt.Sprintf(format, args...))
}
