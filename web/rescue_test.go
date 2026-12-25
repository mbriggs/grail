package web_test

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"testing/fstest"

	"github.com/mbriggs/grail/web"
)

var (
	errRefused = errors.New("not allowed")
	errStale   = errors.New("changed since")
	errPassed  = errors.New("unknown")
	errOther   = errors.New("other")
)

// problems is an error that Go cannot compare, as a validation error can be.
type problems []string

func (problems) Error() string { return "problems" }

type RescueBase struct {
	web.Controller
	trace  *[]string
	fail   map[string]error
	viewer string
}

func (c *RescueBase) at(step string) error {
	*c.trace = append(*c.trace, step)
	return c.fail[step]
}

func (*RescueBase) Filters() web.Filters[*RescueBase] {
	return web.Filters[*RescueBase]{
		{Name: "refuse", Rescue: func(c *RescueBase, _ context.Context, err error) (web.Response, error) {
			_ = c.at("parent")
			c.Header().Set("X-Parent", "yes")
			switch {
			case errors.Is(err, errRefused), errors.Is(err, errStale):
				return web.RenderText("parent for "+c.viewer+c.Notice, 403), nil
			case errors.Is(err, errOther):
				return nil, errors.New("the rescue broke")
			case err.Error() == "nothing":
				return nil, nil
			}
			return nil, err
		}},
		{Before: func(c *RescueBase, _ context.Context) (web.Response, error) {
			c.viewer = "Ada"
			c.Header().Set("X-Before", "yes")
			return nil, c.at("before")
		}},
	}
}

type rescueController struct{ RescueBase }

const rescuePage web.View[*rescueController, string] = "items/broken"

func (*rescueController) Filters() web.Filters[*rescueController] {
	return web.Filters[*rescueController]{
		{Skip: "refuse", Only: []string{"Edit"}},
		{Rescue: func(c *rescueController, _ context.Context, err error) (web.Response, error) {
			_ = c.at("child")
			c.Header().Set("X-Child", "yes")
			if errors.Is(err, errStale) {
				return c.RedirectWithAlert("/items", "Someone changed it."), nil
			}
			return nil, err
		}},
		{Around: func(c *rescueController, _ context.Context, next func() error) error {
			_ = c.at("begin")
			err := next()
			return errors.Join(err, c.at("rollback"))
		}},
		{After: func(c *rescueController, _ context.Context) error { return c.at("after") }},
	}
}

func (*rescueController) Explode() (string, error) { return "", errRefused }

func (c *rescueController) Show(context.Context) (web.Response, error) {
	c.Header().Set("Set-Cookie", "action=1")
	c.Notice = "overwritten"
	if err := c.at("action"); err != nil {
		return nil, err
	}
	if c.Request.URL.Query().Has("page") {
		return web.Render(c, rescuePage, "", 200), nil
	}
	return func(w http.ResponseWriter) error {
		w.WriteHeader(http.StatusCreated)
		_, _ = w.Write([]byte("partial"))
		return c.at("render")
	}, nil
}

func TestRescue(t *testing.T) {
	t.Parallel()
	views, err := web.LoadViews(fstest.MapFS{"items/broken.html.grail": {Data: []byte("half {{ view.Explode() }}")}}, rescuePage)
	if err != nil {
		t.Fatal(err)
	}
	for name, tc := range map[string]struct {
		fail   map[string]error
		target string
		trace  string
		body   string
		alert  string
		status int
	}{
		"success":          {status: 201, body: "partial", trace: "before begin action render after rollback"},
		"action":           {fail: map[string]error{"action": errRefused}, status: 403, body: "parent for Ada", trace: "before begin action rollback child parent"},
		"wrapped":          {fail: map[string]error{"action": errors.Join(errRefused)}, status: 403, body: "parent for Ada", trace: "before begin action rollback child parent"},
		"child first":      {fail: map[string]error{"action": errStale}, status: 302, alert: "yes", trace: "before begin action rollback child"},
		"before":           {fail: map[string]error{"before": errRefused}, status: 403, body: "parent for Ada", trace: "before child parent"},
		"half a page":      {fail: map[string]error{"render": errRefused}, status: 500, trace: "before begin action render rollback"},
		"template":         {target: "/items/1?page", status: 500, trace: "before begin action rollback"},
		"after":            {fail: map[string]error{"after": errRefused}, status: 500, trace: "before begin action render after rollback"},
		"commit":           {fail: map[string]error{"rollback": errRefused}, status: 500, trace: "before begin action render after rollback"},
		"passed on":        {fail: map[string]error{"action": errPassed}, status: 500, trace: "before begin action rollback child parent"},
		"not comparable":   {fail: map[string]error{"before": problems{"a"}}, status: 500, trace: "before child parent"},
		"broken rescue":    {fail: map[string]error{"action": errOther}, status: 500, trace: "before begin action rollback child parent"},
		"no answer":        {fail: map[string]error{"action": errors.New("nothing")}, status: 500, trace: "before begin action rollback child parent"},
		"failed rollback":  {fail: map[string]error{"action": errRefused, "rollback": errOther}, status: 500, trace: "before begin action rollback"},
		"skipped":          {target: "/items/1/edit", fail: map[string]error{"action": errRefused}, status: 500, trace: "before begin action rollback child"},
		"framework status": {fail: map[string]error{"action": &http.MaxBytesError{}}, status: 413, trace: "before begin action rollback child parent"},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			var trace []string
			base := rescueController{RescueBase{Controller: web.Controller{Views: views}, trace: &trace, fail: tc.fail}}
			mux := http.NewServeMux()
			web.NewRoutes(mux).Resources("items", "id", web.BindActions(base, web.Methods[*rescueController]{
				Show: (*rescueController).Show, Edit: (*rescueController).Show,
			}))
			w := httptest.NewRecorder()
			w.Header().Set("X-Middleware", "yes")
			target := tc.target
			if target == "" {
				target = "/items/1"
			}
			mux.ServeHTTP(w, httptest.NewRequestWithContext(t.Context(), "GET", target, nil))
			if got := strings.Join(trace, " "); w.Code != tc.status || got != tc.trace {
				t.Fatalf("%d %s\nwant %d %s", w.Code, got, tc.status, tc.trace)
			}
			if tc.body != "" && w.Body.String() != tc.body {
				t.Errorf("body %q, want %q", w.Body, tc.body)
			}
			h := w.Result().Header
			if h.Get("X-Middleware") != "yes" {
				t.Error("lost a middleware header")
			}
			if tc.status == 201 {
				return
			}
			if h.Get("X-Before") != "" || strings.Contains(h.Get("Set-Cookie"), "action") || tc.status == 403 && h.Get("X-Child") != "" {
				t.Error("kept headers from the failed action", h)
			}
			if (h.Get("Set-Cookie") != "") != (tc.alert != "") {
				t.Error("wrong cookies", h)
			}
		})
	}
}

// A rescued page can show a waiting notice. An error leaves the cookie, as elsewhere.
func TestRescueRestoresNotice(t *testing.T) {
	t.Parallel()
	var trace []string
	base := rescueController{RescueBase{trace: &trace, fail: map[string]error{"action": errRefused}}}
	actions := web.BindActions(base, web.Methods[*rescueController]{Show: (*rescueController).Show, Edit: (*rescueController).Show})
	r := httptest.NewRequestWithContext(t.Context(), "GET", "/items/1", nil)
	sent := httptest.NewRecorder()
	if err := (&web.Controller{Request: r}).RedirectWithNotice("/items/1", "Hello")(sent); err != nil {
		t.Fatal(err)
	}
	r.AddCookie(sent.Result().Cookies()[0])
	w := httptest.NewRecorder()
	actions.Show(w, r)
	if w.Code != 403 || w.Body.String() != "parent for AdaHello" || len(w.Result().Cookies()) != 0 {
		t.Fatal(w.Code, w.Body)
	}

	ctx, cancel := context.WithCancel(t.Context())
	base.fail = map[string]error{"action": errRefused}
	trace = nil
	stop := web.BindActions(base, web.Methods[*rescueController]{Edit: (*rescueController).Show, Show: func(c *rescueController, _ context.Context) (web.Response, error) {
		cancel()
		return nil, c.at("action")
	}})
	stop.Show(httptest.NewRecorder(), httptest.NewRequestWithContext(ctx, "GET", "/items/1", nil))
	if got := strings.Join(trace, " "); got != "before begin action rollback" {
		t.Error("rescued a request that had ended:", got)
	}
}

type haltController struct{ web.Controller }

func (*haltController) Filters() web.Filters[*haltController] {
	return web.Filters[*haltController]{
		{Rescue: func(c *haltController, ctx context.Context, _ error) (web.Response, error) {
			if ctx.Err() != nil || c.Request.Context().Err() != nil {
				return nil, errors.New("rescued with a dead context")
			}
			return web.RenderText("rescued", 422), nil
		}},
		{Around: func(c *haltController, ctx context.Context, next func() error) error {
			ctx, cancel := context.WithCancel(ctx)
			defer cancel()
			c.Request = c.Request.WithContext(ctx)
			if err := next(); err != nil {
				return err
			}
			if c.Request.URL.Query().Has("commit") {
				return errRefused
			}
			return nil
		}},
		{Before: func(c *haltController, _ context.Context) (web.Response, error) {
			if c.Request.URL.Query().Has("commit") {
				return web.RenderText("slow down", 429), nil
			}
			return nil, nil
		}},
	}
}

func (c *haltController) Index(context.Context) (web.Response, error) {
	if c.Request.URL.Query().Has("nothing") {
		return nil, nil
	}
	return nil, errRefused
}

func TestRescueAfterHalt(t *testing.T) {
	t.Parallel()
	actions := web.BindActions(haltController{}, web.Methods[*haltController]{Index: (*haltController).Index})
	for target, want := range map[string]int{
		"/":         422, // The Around canceled only its own context.
		"/?commit":  500, // The Before had already answered.
		"/?nothing": 500, // The action forgot its response, perhaps after a save.
	} {
		w := httptest.NewRecorder()
		actions.Index(w, httptest.NewRequestWithContext(t.Context(), "GET", target, nil))
		if w.Code != want {
			t.Errorf("%s returned %d, want %d: %s", target, w.Code, want, w.Body)
		}
	}
}

type swapController struct{ web.Controller }

func (*swapController) Filters() web.Filters[*swapController] {
	return web.Filters[*swapController]{
		{Rescue: func(*swapController, context.Context, error) (web.Response, error) { return web.Head(422), nil }},
		{Rescue: func(*swapController, context.Context, error) (web.Response, error) { return nil, problems{"another"} }},
	}
}

func (*swapController) Index(context.Context) (web.Response, error) { return nil, problems{"first"} }

// A new failure of the same type is a failure of the Rescue, not the error it was given.
func TestRescueNewError(t *testing.T) {
	t.Parallel()
	actions := web.BindActions(swapController{}, web.Methods[*swapController]{Index: (*swapController).Index})
	w := httptest.NewRecorder()
	actions.Index(w, httptest.NewRequestWithContext(t.Context(), "GET", "/", nil))
	if w.Code != 500 {
		t.Fatal("a parent answered for a broken rescue", w.Code)
	}
}
