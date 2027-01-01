package main

import (
	"bytes"
	"context"
	"encoding/json/v2"
	"errors"
	"flag"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

const routesFixture = `package main

import (
	"fmt"
	"net/http"
	"os"
	"os/signal"
	"context"

	"github.com/mbriggs/grail/web"
)

func show(w http.ResponseWriter, r *http.Request) {}

func main() {
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt)
	defer stop()
	if err := web.CheckEnvironment(os.Getenv); err != nil { panic(err) } // As a generated server does.
	fmt.Println("noise on stdout")
	fmt.Fprintln(os.Stderr, "noise on stderr")
	mux := http.NewServeMux()
	mux.HandleFunc("GET /rooms/{room}", show)
	mux.HandleFunc("DELETE /rooms/{room}", show)
	mux.HandleFunc("GET /rooms", show)
	handler, err := web.App{Env: os.Getenv, Health: true}.Handler(mux)
	if err != nil { panic(err) }
	err = web.Serve(ctx, &http.Server{Addr: os.Getenv("GRAIL_ADDR"), Handler: handler})
	os.WriteFile("stopped", nil, 0600)
	if err != nil { panic(err) }
}
`

func TestRoutesCommand(t *testing.T) {
	t.Parallel()
	root, err := filepath.Abs("../..")
	if err != nil {
		t.Fatal(err)
	}
	dir, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	writeTestModule(t, dir, "example.com/shop", root)
	write := func(name, text string) {
		t.Helper()
		if writeErr := os.WriteFile(filepath.Join(dir, name), []byte(text), 0600); writeErr != nil {
			t.Fatal(writeErr)
		}
	}
	write("main.go", routesFixture)
	write("grail.json", "{}")
	if err = os.Mkdir(filepath.Join(dir, "web"), 0700); err != nil {
		t.Fatal(err)
	}
	// These settings would refuse the command's own request. Run it from a
	// subdirectory, as the other application commands allow.
	app := cli{dir: filepath.Join(dir, "web"), env: map[string]string{
		"GOWORK": "off", "GRAIL_ENV": "", "GRAIL_ALLOWED_HOSTS": "shop.example", "GRAIL_TRUSTED_PROXIES": "10.0.0.0/8",
	}}
	app.dir, err = app.applicationRoot("routes")
	if err != nil || app.dir != dir {
		t.Fatal(app.dir, err)
	}
	ctx, cancel := context.WithTimeout(t.Context(), 2*time.Minute)
	defer cancel()
	list := func(args ...string) (string, error) {
		t.Helper()
		var out bytes.Buffer
		listErr := app.routes(ctx, args, &out)
		return out.String(), listErr
	}
	got, err := list()
	if err != nil {
		t.Fatal(err)
	}
	const want = `GET     /rooms         show  main.go:13
GET     /rooms/{room}  show  main.go:13
DELETE  /rooms/{room}  show  main.go:13
GET     /up            -     -
GET     /up.json       -     -
`
	if got != want {
		t.Errorf("got:\n%s\nwant:\n%s", got, want)
	}
	if _, statErr := os.Stat(filepath.Join(dir, "stopped")); statErr != nil {
		t.Error("left the app running", statErr)
	}
	got, err = list("DELETE", "/rooms/5", "--json")
	var decoded routeList
	if err != nil || json.Unmarshal([]byte(got), &decoded) != nil || len(decoded.Routes) != 1 {
		t.Fatal(got, err)
	}
	if r := decoded.Routes[0]; r.Pattern != "DELETE /rooms/{room}" || r.Method != "DELETE" || r.Path != "/rooms/{room}" || r.File != "main.go" || r.Line != 13 || r.SetupLine != 23 {
		t.Errorf("%+v", r)
	}
	if got, err = list("--json", "/nope"); err == nil || !strings.Contains(err.Error(), "no route matches /nope") || got != `{"routes":[]}`+"\n" {
		t.Error(got, err)
	}

	write("main.go", strings.Replace(routesFixture, "	mux := ", "	fmt.Fprintln(os.Stderr, \"no such table\")\n	os.Exit(3)\n	mux := ", 1))
	if got, err = list(); got != "" || err == nil || !strings.Contains(err.Error(), "exit status 3") || !strings.Contains(err.Error(), "no such table") {
		t.Error(got, err)
	}
	// It reports its address and then fails.
	write("main.go", strings.Replace(routesFixture, "Handler: handler}", "Handler: http.HandlerFunc(func(http.ResponseWriter, *http.Request) { _ = handler; fmt.Fprintln(os.Stderr, \"too late\"); os.Exit(4) })}", 1))
	if got, err = list(); got != "" || err == nil || !strings.Contains(err.Error(), "too late") {
		t.Error(got, err)
	}
	app.env["GRAIL_ENV"] = "production"
	if _, err = list(); err == nil || !strings.Contains(err.Error(), "requires development") {
		t.Error(err)
	}
	app.env["GRAIL_ENV"] = "development"
	write("main.go", strings.Replace(strings.Replace(routesFixture, "Handler: handler", "Handler: mux", 1), "handler, err :=", "_, err :=", 1))
	if _, err = list(); err == nil || !strings.Contains(err.Error(), "404 Not Found instead of listing its routes") {
		t.Error(err)
	}
	write("main.go", strings.Replace(routesFixture, "	mux := ", "	os.WriteFile(\"hanging\", nil, 0600)\n	<-ctx.Done()\n	os.WriteFile(\"interrupted\", nil, 0600)\n	os.Exit(0)\n	mux := ", 1))
	interrupted, stop := context.WithCancel(ctx)
	defer stop()
	go func() {
		for interrupted.Err() == nil {
			if _, statErr := os.Stat(filepath.Join(dir, "hanging")); statErr == nil {
				stop()
			}
			time.Sleep(10 * time.Millisecond)
		}
	}()
	if err = app.routes(interrupted, nil, new(bytes.Buffer)); err == nil || ctx.Err() != nil {
		t.Error("ignored Ctrl-C", err)
	}
	if _, err = os.Stat(filepath.Join(dir, "interrupted")); err != nil {
		t.Error("left a hanging app", err)
	}
}

func TestPrintRoutes(t *testing.T) {
	t.Parallel()
	var routes []reportRoute
	for _, pattern := range []string{"GET /release notes", "POST \t/a\tb\nc", "example.com/"} {
		method, path := splitPattern(pattern)
		routes = append(routes, reportRoute{Pattern: pattern, Method: method, Path: path})
	}
	var out bytes.Buffer
	if err := printRoutes(&out, routes); err != nil {
		t.Fatal(err)
	}
	const want = "GET   /release notes  -  -\nPOST  \"/a\\tb\\nc\"      -  -\nAny   example.com/    -  -\n"
	if out.String() != want {
		t.Errorf("got:\n%s\nwant:\n%s", out.String(), want)
	}
	// The other host takes every address.
	if found := filterRoutes(routes, []string{"/release%20notes"}); len(found) != 2 || found[0].Path != "/release notes" {
		t.Error("missed an address with a space", found)
	}
}

func TestEmptyRoutes(t *testing.T) {
	t.Parallel()
	one := []reportRoute{{Method: "GET", Path: "/a"}}
	for _, test := range []struct {
		filter      []string
		list        routeList
		notes, want string
	}{
		{list: routeList{Routes: one}},
		{list: routeList{}, notes: "The app has no routes.\n"},
		{list: routeList{}, filter: []string{"GET", "/b"}, want: "no route matches GET /b"},
		{list: routeList{Routes: one, Truncated: true}, notes: "The app has more routes than it could send.\n"},
		// The missing routes might match, so don't claim that none do.
		{list: routeList{Truncated: true}, want: "The ones it sent have no match"},
		{list: routeList{Truncated: true}, filter: []string{"/b"}, want: "The ones it sent have no match"},
	} {
		var out, notes bytes.Buffer
		err := test.list.print(&out, &notes, test.filter, false)
		if notes.String() != test.notes || (err != nil) != (test.want != "") || err != nil && !strings.Contains(err.Error(), test.want) {
			t.Errorf("%+v: %q, %v", test, notes.String(), err)
		}
	}
	for args, want := range map[string]string{"a --json b": "[a b] true", "--json": "[] true", "-- --json": "[--json] false"} {
		filter, structured, err := routesArgs(strings.Fields(args))
		if got := fmt.Sprint(filter, structured); err != nil || got != want {
			t.Errorf("%s: %s, %v", args, got, err)
		}
	}
	if _, _, err := routesArgs([]string{"-h"}); !errors.Is(err, flag.ErrHelp) {
		t.Error(err)
	}
}

func TestFilterRoutes(t *testing.T) {
	t.Parallel()
	routes := []reportRoute{
		{Pattern: "POST /products"}, {Pattern: "GET /posts", Handler: "PostsController.Index"}, {Pattern: "GET /products", Handler: "ProductsController.Index", File: "web/products.go", Line: 9, SetupFile: "web/routes.go", SetupLine: 4},
		{Pattern: "GET /rooms/{room}/@{message}"}, {Pattern: "GET /files/{rest...}"}, {Pattern: "GET /sub/"}, {Pattern: "GET /{$}"},
		{Pattern: "example.com/a%2Fb"}, {Pattern: "/anything"}, {Pattern: "GET /api/up"},
	}
	for i := range routes {
		routes[i].Method, routes[i].Path = splitPattern(routes[i].Pattern)
	}
	for filter, want := range map[string]string{
		"":                                    "/{$} /anything /api/up /files/{rest...} /posts GET /products POST /products /rooms/{room}/@{message} /sub/ example.com/a%2Fb",
		"POST":                                "/anything POST /products example.com/a%2Fb",
		"post":                                "/posts POST /products",
		"get /products":                       "GET /products",
		"WEB/products.go:9":                   "GET /products",
		"any /anything":                       "/anything",
		"up":                                  "/api/up",
		"API":                                 "/api/up",
		"routes.go:4":                         "GET /products",
		"/":                                   "/{$}",
		"https://shop.example":                "/{$}",
		"HEAD /products":                      "GET /products",
		"/rooms/{room}":                       "/rooms/{room}/@{message}",
		"/rooms/5/@9":                         "/rooms/{room}/@{message}",
		"/rooms/5/@":                          "",
		"/rooms/5":                            "",
		"/files/a/b":                          "/files/{rest...}",
		"/sub/x/y":                            "/sub/",
		"/a%2fb":                              "example.com/a%2Fb",
		"https://shop.example/products?q=1#a": "GET /products POST /products",
	} {
		var got []string
		for _, r := range filterRoutes(routes, []string{filter}) {
			method, path := r.Method, r.Path
			if path != "/products" {
				method = ""
			}
			got = append(got, strings.TrimSpace(method+" "+path))
		}
		if strings.Join(got, " ") != want {
			t.Errorf("%q: got %q, want %q", filter, strings.Join(got, " "), want)
		}
	}
}
