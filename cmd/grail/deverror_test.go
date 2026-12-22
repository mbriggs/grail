package main

import (
	"context"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"testing/fstest"

	"github.com/mbriggs/grail/internal/deverror"
	"github.com/mbriggs/grail/web"
)

type causeController struct{ web.Controller }

// causeServer puts the real proxy in front of a real app stack.
func causeServer(t *testing.T, app web.App, mux *http.ServeMux) http.Handler {
	t.Helper()
	trust, err := newProxyTrust("")
	if err != nil {
		t.Fatal(err)
	}
	app.Env = func(key string) string {
		return map[string]string{"GRAIL_TRUSTED_PROXIES": trust.env, deverror.Env: trust.token}[key]
	}
	h, err := app.Handler(mux)
	if err != nil {
		t.Fatal(err)
	}
	backend := httptest.NewUnstartedServer(h)
	backend.Config.ErrorLog = nil
	backend.Start()
	t.Cleanup(backend.Close)

	// Reaching the app directly must reveal nothing, even with a guess.
	r, err := http.NewRequestWithContext(t.Context(), "GET", backend.URL+"/error", nil)
	if err != nil {
		t.Fatal(err)
	}
	r.Header.Set("Accept", "text/html")
	r.Header.Set("X-Forwarded-Proto", "http")
	r.Header.Set("X-Forwarded-For", "127.0.0.1")
	r.Header.Set(deverror.Token, "guess")
	resp, err := backend.Client().Do(r)
	if err != nil {
		t.Fatal(err)
	}
	body, _ := io.ReadAll(resp.Body)
	_ = resp.Body.Close()
	if resp.Header.Get(deverror.Header) != "" || strings.Contains(string(body), "no such table") {
		t.Fatal("the app revealed a cause without the proxy")
	}
	return trust.app(backend.Listener.Addr().String())
}

func fail(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Etag", `"old"`)
	web.Failure(w, r, errors.New("no such table: <products>"))
}

func causeRoutes() *http.ServeMux {
	mux := http.NewServeMux()
	mux.HandleFunc("GET /error", fail)
	mux.HandleFunc("GET /panic", func(http.ResponseWriter, *http.Request) {
		panic("nil map in products")
	})
	mux.HandleFunc("GET /late", func(w http.ResponseWriter, _ *http.Request) {
		_, _ = io.WriteString(w, "partial page")
		_ = http.NewResponseController(w).Flush()
		panic("too late to explain")
	})
	mux.HandleFunc("GET /export", func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		w.Header().Set("Content-Length", "2")
		w.Header().Set("Content-Disposition", "attachment")
		panic("export failed")
	})
	mux.HandleFunc("GET /nil", func(w http.ResponseWriter, r *http.Request) { web.Failure(w, r, nil) })
	mux.HandleFunc("GET /buffered", func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Length", "2")
		_, _ = io.WriteString(w, "OK")
		panic("too late to explain")
	})
	mux.HandleFunc("GET /json", func(w http.ResponseWriter, r *http.Request) {
		deverror.Attach(r.Context(), w, deverror.Detail{Message: "no such table"})
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(500)
		_, _ = io.WriteString(w, `{"error":true}`)
	})
	return mux
}

func TestErrorPage(t *testing.T) {
	t.Parallel()
	for _, custom := range []string{"", "<h1>Custom page</h1>"} {
		public := http.NewServeMux() // These routes need no form token.
		public.HandleFunc("POST /submit", fail)
		h := causeServer(t, web.App{InternalServerError: custom, Public: public}, causeRoutes())
		request := func(method, path string, header ...[2]string) *httptest.ResponseRecorder {
			t.Helper()
			r := httptest.NewRequestWithContext(t.Context(), method, "http://localhost:3000"+path, nil)
			r.RemoteAddr = "127.0.0.1:5000"
			r.Header.Set("Accept", "text/html")
			r.Header.Set("Sec-Fetch-Site", "same-origin")
			for _, v := range header {
				if v[0] == "Host" {
					r.Host = v[1]
				}
				r.Header.Set(v[0], v[1])
			}
			w := httptest.NewRecorder()
			h.ServeHTTP(w, r)
			if w.Header().Get(deverror.Header) != "" {
				t.Errorf("%s %s leaked the private header", method, path)
			}
			return w
		}
		w := request("GET", "/error")
		body := w.Body.String()
		if w.Code != 500 || w.Header().Get("X-Request-ID") == "" || w.Header().Get("Etag") != "" || w.Header().Get("Cache-Control") != "no-store" {
			t.Error(w.Code, w.Header())
		}
		for _, want := range []string{"Application error", "no such table: &lt;products&gt;", "GET /error", w.Header().Get("X-Request-ID"), "refresh this page"} {
			if !strings.Contains(body, want) {
				t.Errorf("missing %q in %s", want, body)
			}
		}
		if strings.Contains(body, buildHeader) || strings.Contains(body, "was not sent") {
			t.Error("offered to repeat a request that ran", body)
		}
		if body := request("POST", "/submit").Body.String(); !strings.Contains(body, "may have saved") || strings.Contains(body, "was not sent") {
			t.Error(body)
		}
		if w := request("GET", "/panic"); w.Code != 500 || !strings.Contains(w.Body.String(), "nil map in products") || !strings.Contains(w.Body.String(), "deverror_test.go") {
			t.Error(w.Code, w.Body.String())
		}
		if w := request("GET", "/export"); w.Code != 500 || !strings.Contains(w.Body.String(), "export failed") || w.Header().Get("Content-Disposition") != "" {
			t.Error(w.Code, w.Header(), w.Body.String())
		}
		if body := request("GET", "/nil").Body.String(); strings.Contains(body, "Panic") {
			t.Error(body)
		}
		if body := request("GET", "/json").Body.String(); body != `{"error":true}` {
			t.Error(body)
		}
		for _, header := range [][2]string{
			{"Accept", "application/json"}, {"Accept", "*/*"}, {"Accept", "application/json, text/html;q=0"}, {"Turbo-Frame", "products"},
			{"Host", "rebound.example"}, {"X-Forwarded-For", "203.0.113.4"}, {deverror.Token, "guess"},
		} {
			hidden := header[0] != deverror.Token
			if w := request("GET", "/error", header); w.Code != 500 || strings.Contains(w.Body.String(), "no such table") == hidden {
				t.Errorf("%v: %d %s", header, w.Code, w.Body.String())
			}
		}
		if w := request("HEAD", "/error"); w.Code != 500 || w.Body.Len() != 0 {
			t.Error("HEAD", w.Code, w.Body.String())
		}
	}
}

// A response that has started cannot be replaced. The browser must still see
// it break instead of taking the partial page as complete.
func TestErrorPageAfterStart(t *testing.T) {
	t.Parallel()
	front := httptest.NewServer(causeServer(t, web.App{}, causeRoutes()))
	defer front.Close()
	// The buffered response never left the app, so the proxy answers for it.
	for path, status := range map[string]int{"/late": 200, "/buffered": 502} {
		r, err := http.NewRequestWithContext(t.Context(), "GET", front.URL+path, nil)
		if err != nil {
			t.Fatal(err)
		}
		r.Header.Set("Accept", "text/html")
		resp, err := front.Client().Do(r)
		if err != nil {
			t.Fatal(err)
		}
		body, err := io.ReadAll(resp.Body)
		_ = resp.Body.Close()
		if resp.StatusCode != status || (err == nil) != (status == 502) || strings.Contains(string(body), "too late") {
			t.Errorf("%s: %d %q, %v", path, resp.StatusCode, body, err)
		}
	}
}

// Stockroom wraps one App in another. The outer one consumes the token.
func TestErrorPageNestedApps(t *testing.T) {
	t.Parallel()
	trust, err := newProxyTrust("")
	if err != nil {
		t.Fatal(err)
	}
	env := func(key string) string { return map[string]string{deverror.Env: trust.token}[key] }
	inner, err := web.App{Env: env}.Handler(causeRoutes())
	if err != nil {
		t.Fatal(err)
	}
	outer := http.NewServeMux()
	outer.Handle("/", inner)
	h, err := web.App{Env: env}.Handler(outer)
	if err != nil {
		t.Fatal(err)
	}
	backend := httptest.NewServer(h)
	defer backend.Close()
	app := trust.app(backend.Listener.Addr().String())
	for path, want := range map[string]string{"/error": "no such table", "/panic": "nil map in products"} {
		r := httptest.NewRequestWithContext(t.Context(), "GET", "http://localhost:3000"+path, nil)
		r.RemoteAddr = "127.0.0.1:5000"
		r.Header.Set("Accept", "text/html")
		w := httptest.NewRecorder()
		app.ServeHTTP(w, r)
		if w.Code != 500 || !strings.Contains(w.Body.String(), want) {
			t.Errorf("%s: %d %s", path, w.Code, w.Body.String())
		}
	}
}

// The second request matters: the loader compiles each rejected edit once.
func TestTemplateErrorPage(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	write := func(src string) {
		t.Helper()
		if err := os.WriteFile(filepath.Join(dir, "show.html.grail"), []byte(src), 0600); err != nil {
			t.Fatal(err)
		}
	}
	calls := 0
	show := web.Page("show", func(*causeController, context.Context) (string, error) {
		calls++
		return "desk", nil
	})
	write("first {{ data }}")
	var c causeController
	c.Views = web.MustLoadApplicationViews(fstest.MapFS{}, dir, show)
	mux := causeRoutes()
	actions := web.BindActions(c, web.Methods[*causeController]{Index: show.Run, Create: show.Run})
	mux.HandleFunc("GET /show", actions.Index)
	public := http.NewServeMux()
	public.HandleFunc("POST /show", actions.Create)
	h := causeServer(t, web.App{Public: public}, mux)
	send := func(method string) *httptest.ResponseRecorder {
		r := httptest.NewRequestWithContext(t.Context(), method, "http://localhost:3000/show", nil)
		r.RemoteAddr = "127.0.0.1:5000"
		r.Header.Set("Accept", "text/html")
		r.Header.Set("Sec-Fetch-Site", "same-origin")
		w := httptest.NewRecorder()
		h.ServeHTTP(w, r)
		return w
	}
	if w := send("GET"); w.Body.String() != "first desk" {
		t.Fatal(w.Code, w.Body.String())
	}
	kept := c.Views.Snapshot()
	write("broken\n{{ data.Missing }}")
	for _, method := range []string{"GET", "GET", "POST"} {
		w := send(method)
		if w.Code != 503 || !strings.Contains(w.Body.String(), "show.html.grail:2") || strings.Contains(w.Body.String(), "may have saved") {
			t.Errorf("%s: %d %s", method, w.Code, w.Body.String())
		}
	}
	if calls != 1 || c.Views.Snapshot() != kept {
		t.Error("ran an action or lost the last working version", calls)
	}
	write("repaired {{ data }}")
	if w := send("GET"); w.Body.String() != "repaired desk" {
		t.Error(w.Code, w.Body.String())
	}
}
