package web_test

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/mbriggs/grail/internal/deverror"
	"github.com/mbriggs/grail/web"
)

var errBoom = errors.New("boom")

type failingController struct{ web.Controller }

// Show is never the culprit. Other methods answer under its name.
func (*failingController) Show(context.Context) (web.Response, error) { return web.Head(200), nil }
func (*failingController) read(context.Context) (web.Response, error) { return nil, errBoom }
func (*failingController) load(context.Context, int64) (int, error)   { return 0, errBoom }
func (*failingController) save(context.Context, int64, int64) (web.Response, error) {
	return nil, errBoom
}

func (c *failingController) recovered(ctx context.Context) (web.Response, error) {
	if _, err := web.WithID((*failingController).load)(c, ctx); err == nil {
		return nil, errors.New("loaded")
	}
	return func(http.ResponseWriter) error { return errors.New("render") }, nil
}

func (*failingController) loadAgain(context.Context, int64) (web.Response, error) {
	return nil, errBoom
}

func (c *failingController) retried(ctx context.Context) (web.Response, error) {
	if _, err := web.WithID((*failingController).load)(c, ctx); err == nil {
		return nil, errors.New("loaded")
	}
	return web.WithID((*failingController).loadAgain)(c, ctx)
}

func (c *failingController) reused(ctx context.Context) (web.Response, error) {
	if _, err := web.WithID((*failingController).load)(c, ctx); err == nil {
		return nil, errors.New("loaded")
	}
	return func(http.ResponseWriter) error { return errBoom }, nil
}

func (*failingController) Filters() web.Filters[*failingController] {
	return web.Filters[*failingController]{
		{Only: []string{"Refused"}, Before: func(*failingController, context.Context) (web.Response, error) { return nil, errBoom }},
		{Only: []string{"Wrapped", "Replaced"}, Around: func(c *failingController, _ context.Context, next func() error) error {
			err := next()
			if c.Request.URL.Path == "/replaced/1" {
				return errors.New("another")
			}
			return fmt.Errorf("around: %w", err)
		}},
	}
}

func reportFromApp(w http.ResponseWriter, r *http.Request) { web.Failure(w, r, errBoom) }

// An error that the app reports has a trace from that call. One that it
// returns has only the name of the method that did, however it was wrapped.
func TestFailureSource(t *testing.T) {
	t.Parallel()
	page := web.Page("failing/show", web.WithID((*failingController).load))
	actions := web.BindActions(failingController{}, web.Methods[*failingController]{
		Show: page.Run, Index: (*failingController).read, Update: web.WithVersion((*failingController).save),
		Custom: map[string]func(*failingController, context.Context) (web.Response, error){
			"Refused": (*failingController).Show, "Wrapped": (*failingController).read, "Replaced": (*failingController).read, "Recovered": (*failingController).recovered,
			"Retried": (*failingController).retried, "Reused": (*failingController).reused,
		},
	})
	mux := http.NewServeMux()
	mux.HandleFunc("GET /reported/{id}", reportFromApp)
	mux.HandleFunc("GET /index/{id}", actions.Index)
	mux.HandleFunc("GET /page/{id}", actions.Show)
	api := http.NewServeMux() // It takes forms without a token.
	api.HandleFunc("POST /version/{id}", func(w http.ResponseWriter, r *http.Request) {
		if err := r.ParseForm(); err != nil {
			t.Error(err)
		}
		actions.Update(w, r)
	})
	for _, name := range []string{"Refused", "Wrapped", "Replaced", "Recovered", "Retried", "Reused"} {
		mux.HandleFunc("GET /"+strings.ToLower(name)+"/{id}", actions.Custom(name))
	}
	h, err := web.App{API: api, Env: func(key string) string { return map[string]string{deverror.Env: "run"}[key] }}.Handler(mux)
	if err != nil {
		t.Fatal(err)
	}
	const pkg = "github.com/mbriggs/grail/web_test."
	for path, want := range map[string]struct{ call, by string }{
		"/reported/1": {call: pkg + "reportFromApp("},
		"/index/1":    {by: pkg + "(*failingController).read"},
		"/page/1":     {by: pkg + "(*failingController).load"},
		"/version/1":  {by: pkg + "(*failingController).save"},
		"/wrapped/1":  {by: pkg + "(*failingController).read"},
		"/replaced/1": {by: pkg + "(*failingController).read"}, // Grail keeps the action's error too.
		// The method went on without its data, and then its response failed.
		"/recovered/1": {},
		// Both of these fail again with the value that they recovered from.
		"/retried/1": {by: pkg + "(*failingController).loadAgain"},
		"/reused/1":  {},
		"/refused/1": {},
	} {
		method, body := "GET", ""
		if path == "/version/1" {
			method, body = "POST", "version=1"
		}
		r := httptest.NewRequestWithContext(t.Context(), method, path, strings.NewReader(body))
		r.Header.Set("Content-Type", "application/x-www-form-urlencoded")
		r.Header.Set(deverror.Token, "run")
		w := httptest.NewRecorder()
		h.ServeHTTP(w, r)
		d, ok := deverror.Take(w.Header())
		lines := append(strings.Split(d.Stack, "\n"), "")
		if !ok || d.ReturnedBy != want.by || (d.Stack != "") != (want.call != "") || !strings.HasPrefix(lines[1], want.call) {
			t.Errorf("%s: %d %t %q\n%s", path, w.Code, ok, d.ReturnedBy, d.Stack)
		}
	}
}
