package web_test

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/mbriggs/grail/cache/memory"
	"github.com/mbriggs/grail/web"
)

type brokenCounter struct{}

var errCounter = errors.New("counter store failed")

func (brokenCounter) Increment(context.Context, string, time.Duration) (int64, error) {
	return 0, errCounter
}
func (brokenCounter) ReadCounter(context.Context, string) (int64, bool, error) {
	return 0, false, errCounter
}

func TestCheckAndRecord(t *testing.T) {
	t.Parallel()
	ctx, counts := t.Context(), memory.NewCounters(1<<16)
	builds := web.RateLimit{Scope: "builds", Max: 2, Within: time.Hour}
	for range 2 {
		// Checking uses nothing up.
		for range 3 {
			if err := builds.Check(ctx, counts, web.Everyone); err != nil {
				t.Fatal(err)
			}
		}
		if err := builds.Record(ctx, counts, web.Everyone); err != nil {
			t.Fatal(err)
		}
	}
	refusal, ok := errors.AsType[*web.ThrottleError](builds.Check(ctx, counts, web.Everyone))
	if !ok || *refusal != (web.ThrottleError{Scope: "builds", Status: 429, RetryAfter: time.Hour}) || refusal.Error() == "" {
		t.Fatal(refusal)
	}
	if err := builds.Check(ctx, counts, "ana"); err != nil {
		t.Error("another key", err)
	}
	// Work that was done is never refused.
	if err := builds.Record(ctx, counts, web.Everyone); err != nil {
		t.Error(err)
	}
	own := web.RateLimit{Scope: "builds", Max: 1, Within: time.Hour, Counter: memory.NewCounters(1 << 16)}
	if err := own.Check(ctx, counts, web.Everyone); err != nil {
		t.Error("a limit's own counter", err)
	}
	if allowed, err := own.Allow(ctx, nil, "ana"); !allowed || err != nil {
		t.Error(allowed, err)
	}
	if err := own.Attempt(ctx, nil, "bo"); err != nil {
		t.Error("first attempt", err)
	}
	if refused, ok := errors.AsType[*web.ThrottleError](own.Attempt(ctx, nil, "bo")); !ok || refused.Status != 429 {
		t.Error("second attempt", refused)
	}
	for name, err := range map[string]error{
		"attempt":     builds.Attempt(ctx, brokenCounter{}, "ana"),
		"attempt key": builds.Attempt(ctx, counts, ""),
		"key":         builds.Check(ctx, counts, ""),
		"record key":  builds.Record(ctx, counts, ""),
		"counter":     builds.Check(ctx, nil, "ana"),
		"limit":       web.RateLimit{Scope: "x", Max: 1}.Check(ctx, counts, "ana"),
		"read":        builds.Check(ctx, brokenCounter{}, "ana"),
		"write":       builds.Record(ctx, brokenCounter{}, "ana"),
	} {
		if err == nil || web.ErrorStatus(err) != 500 {
			t.Error(name, err)
		}
	}
}

type throttledController struct {
	web.Controller
	fail error
}

func (c *throttledController) Filters() web.Filters[*throttledController] {
	return web.Filters[*throttledController]{
		{Rescue: web.JSONErrors[*throttledController], Only: []string{"Create"}},
		{Rescue: (*throttledController).explain, Only: []string{"Show"}},
	}
}

func (c *throttledController) explain(_ context.Context, err error) (web.Response, error) {
	busy, ok := errors.AsType[*web.ThrottleError](err)
	if !ok {
		return nil, err
	}
	switch c.Query.Get("answer") {
	case "own":
		c.Header().Set("Retry-After", "7")
	case "page":
		return web.RenderText("sorry", 200), nil
	}
	return web.RenderText(busy.Scope+" are resting", busy.Status), nil
}

func (c *throttledController) act(context.Context) (web.Response, error) { return nil, c.fail }

func TestThrottleErrorAnswers(t *testing.T) {
	t.Parallel()
	routes := func(err error) http.Handler {
		act := (*throttledController).act
		mux := http.NewServeMux()
		web.NewRoutes(mux).Resources("things", "id", web.BindActions(throttledController{fail: err},
			web.Methods[*throttledController]{Index: act, Create: act, Show: act}))
		return mux
	}
	limited := routes(&web.ThrottleError{Scope: "builds", Status: 429, RetryAfter: 1500 * time.Millisecond})
	busy := routes(&web.ThrottleError{Scope: "uploads", Status: 503, RetryAfter: time.Second})
	for _, tc := range []struct {
		name        string
		client      http.Handler
		method      string
		path        string
		status      int
		after, body string
	}{
		{"plain limit", limited, "GET", "/things", 429, "2", "Try again later.\n"},
		{"plain busy", busy, "GET", "/things", 503, "1", "Uploads busy. Try again.\n"},
		{"JSON limit", limited, "POST", "/things", 429, "2", `{"error":"Too many requests. Try again later."}` + "\n"},
		{"JSON busy", busy, "POST", "/things", 503, "1", `{"error":"Too busy. Try again soon."}` + "\n"},
		{"rescued", limited, "GET", "/things/1", 429, "2", "builds are resting"},
		{"own header", limited, "GET", "/things/1?answer=own", 429, "7", "builds are resting"},
		{"another status", limited, "GET", "/things/1?answer=page", 200, "", "sorry"},
	} {
		w := httptest.NewRecorder()
		tc.client.ServeHTTP(w, httptest.NewRequestWithContext(t.Context(), tc.method, tc.path, http.NoBody))
		if w.Code != tc.status || w.Body.String() != tc.body {
			t.Errorf("%s: %d %q", tc.name, w.Code, w.Body)
		}
		if got := w.Header().Get("Retry-After"); got != tc.after {
			t.Errorf("%s: Retry-After %q", tc.name, got)
		}
	}
	// Only a limit's two statuses are taken from an error. Other causes still count.
	for _, err := range []error{&web.ThrottleError{Scope: "x", Status: 500}, &web.ThrottleError{Scope: "x", Status: 200},
		errors.Join(&web.ThrottleError{Scope: "x", Status: 429}, errCounter)} {
		w := httptest.NewRecorder()
		routes(err).ServeHTTP(w, httptest.NewRequestWithContext(t.Context(), "GET", "/things", http.NoBody))
		if w.Code != 500 {
			t.Error(err, w.Code)
		}
	}
}
