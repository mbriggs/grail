package web_test

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"testing/fstest"

	"github.com/mbriggs/grail/helper"
	"github.com/mbriggs/grail/web"
)

type featured struct {
	ID     int64
	Query  string
	Button helper.ButtonOptions
}

type featuresController struct {
	web.Controller
	fail error
}

const featuredChange web.TurboStreamView[*featuresController, featured] = "features/change"

func (c *featuresController) Update(_ context.Context) (web.Response, error) {
	if c.fail != nil {
		return nil, c.fail
	}
	if c.Query.Has("cache") {
		c.Header().Set("Cache-Control", "private, max-age=5")
	}
	if c.WantsTurboStream() {
		return featuredChange.Render(c, featured{ID: 7, Query: "/features?sort=name&q=a", Button: helper.ButtonOptions{Method: "delete", Params: map[string]any{"from": "page"}}}, http.StatusUnprocessableEntity), nil
	}
	return c.Redirect("/features"), nil
}

func (c *featuresController) Show(_ context.Context) (web.Response, error) {
	return featuredChange.Render(c, featured{ID: 7, Query: "/features"}, http.StatusOK), nil
}

func (*featuresController) Filters() web.Filters[*featuresController] {
	return web.Filters[*featuresController]{{Rescue: func(c *featuresController, _ context.Context, err error) (web.Response, error) {
		return web.Head(http.StatusTeapot), nil
	}}}
}

func featureViews(t *testing.T) *web.ViewSet {
	t.Helper()
	views, err := web.LoadViews(fstest.MapFS{
		// The layout calls a helper that doesn't exist, so loading it for a stream fails.
		"layouts/application.html.grail": {Data: []byte(`{{ Missing() }}{% yield %}`)},
		"features/change.html.grail": {Data: []byte(`{% TurboStream("replace", "feature_" + data.ID, method: "morph") do %}{{ ButtonTo("Take out", "/features", method: "patch", params: {featured: "0", "ids[]": [data.ID, 9]}, form: {data: {keeps_edits: true}}, content: ContentTag("b", "x")) }}{% end %}` +
			`{{ HiddenFields(data.Query, except: ["q"]) }}{{ LinkTo("Next", PathWith(data.Query, {page: 2, sort: nil})) }}{{ TurboStream("remove", "row") }}{{ ButtonTo("Go", "/features", data.Button) }}{% ButtonTo("/features", data.Button) do %}Block{% end %}`)},
	}, featuredChange)
	if err != nil {
		t.Fatal(err)
	}
	return views
}

func TestTurboStreamView(t *testing.T) {
	t.Parallel()
	actions := web.BindActions(featuresController{Controller: web.Controller{Views: featureViews(t)}}, web.Methods[*featuresController]{Custom: web.Custom[*featuresController]{"Change": (*featuresController).Update}})
	mux := http.NewServeMux()
	// A GET, so that the test needs no token of its own to get one in the answer.
	mux.Handle("GET /features", actions.Custom("Change"))
	server := web.FormProtection{}.Handler(mux)
	do := func(target string, accept ...string) *httptest.ResponseRecorder {
		r := httptest.NewRequestWithContext(t.Context(), "GET", target, nil)
		r.Header["Accept"] = accept
		w := httptest.NewRecorder()
		server.ServeHTTP(w, r)
		return w
	}
	const turbo = "text/vnd.turbo-stream.html, text/html, application/xhtml+xml"
	for _, accept := range [][]string{{turbo}, {"text/html", "text/vnd.turbo-stream.html;q=0.5"}} {
		w := do("/features", accept...)
		body := w.Body.String()
		if w.Code != 422 || w.Header().Get("Content-Type") != "text/vnd.turbo-stream.html; charset=utf-8" || w.Header().Get("Cache-Control") != "no-store" {
			t.Fatal(w.Code, w.Header(), body)
		}
		for _, want := range []string{`<turbo-stream action="replace" target="feature_7" method="morph"><template><form action="/features" method="post" data-keeps-edits="true">`,
			`name="authenticity_token"`, `<input type="hidden" name="featured" value="0"><input type="hidden" name="ids[]" value="7"><input type="hidden" name="ids[]" value="9"><button type="submit"><b>x</b>Take out</button></form></template></turbo-stream>`,
			`<a href="/features?page=2&amp;q=a">Next</a><turbo-stream action="remove" target="row"></turbo-stream>`,
			`value="DELETE"><input type="hidden" name="from" value="page"><button type="submit">Go</button>`, `name="from" value="page"><button type="submit">Block</button>`} {
			if !strings.Contains(body, want) {
				t.Errorf("missing %s in\n%s", want, body)
			}
		}
	}
	for _, accept := range [][]string{nil, {"*/*"}, {"text/*"}, {"text/html"}, {"text/vnd.turbo-stream.html;q=0, text/html"}} {
		if w := do("/features", accept...); w.Code != 302 || !strings.Contains(w.Header().Get("Vary"), "Accept") {
			t.Error(accept, w.Code, w.Header())
		}
	}
	if w := do("/features?cache", turbo); w.Header().Get("Cache-Control") != "private, max-age=5" {
		t.Error("replaced the action's own policy", w.Header())
	}
}

// The change may not show the notice, so it stays for the next whole page.
func TestTurboStreamNotice(t *testing.T) {
	t.Parallel()
	c := featuresController{Controller: web.Controller{Views: featureViews(t)}}
	actions := web.BindActions(c, web.Methods[*featuresController]{Index: (*featuresController).Show})
	mux := http.NewServeMux()
	web.NewRoutes(mux).Resources("features", "id", actions)
	sent := httptest.NewRecorder()
	err := web.Dispatch(sent, httptest.NewRequestWithContext(t.Context(), "POST", "/features", nil), web.Controller{}, func(c *web.Controller, _ context.Context) (web.Response, error) {
		return c.RedirectWithNotice("/features", "Saved."), nil
	})
	if err != nil {
		t.Fatal(err)
	}
	r := httptest.NewRequestWithContext(t.Context(), "GET", "/features", nil)
	r.AddCookie(sent.Result().Cookies()[0]) //nolint:bodyclose // A recorder has nothing to close.
	w := httptest.NewRecorder()
	web.FormProtection{}.Handler(mux).ServeHTTP(w, r)
	if w.Code != 200 || w.Header().Get("Cache-Control") != "private, no-store" || strings.Contains(strings.Join(w.Header().Values("Set-Cookie"), " "), "grail_notice") {
		t.Fatal("used up the notice", w.Code, w.Header())
	}
}

func TestSkippedRescue(t *testing.T) { //nolint:paralleltest // It replaces the process logger.
	var log bytes.Buffer
	previous := slog.Default()
	slog.SetDefault(slog.New(slog.NewTextHandler(&log, nil)))
	t.Cleanup(func() { slog.SetDefault(previous) })
	refused, cause := errors.New("refused"), errors.New("bad file")
	for _, test := range []struct {
		err    error
		status int
		logged bool
	}{{fmt.Errorf("%w: %v", refused, cause), 418, false}, {fmt.Errorf("%w: %w", refused, cause), 500, true}} { //nolint:errorlint // The plain cause is the point.
		log.Reset()
		c := featuresController{fail: test.err}
		w := httptest.NewRecorder()
		web.BindActions(c, web.Methods[*featuresController]{Create: (*featuresController).Update}).Create(w, httptest.NewRequestWithContext(t.Context(), "POST", "/", nil))
		if w.Code != test.status || strings.Contains(log.String(), "Rescue wasn't asked") != test.logged || strings.Contains(log.String(), "bad file") {
			t.Error(test.err, w.Code, log.String())
		}
	}
}
