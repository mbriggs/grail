package web_test

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"net/url"
	"testing"
	"time"

	"github.com/mbriggs/grail/cache/memory"
	"github.com/mbriggs/grail/web"
	"github.com/mbriggs/grail/web/webtest"
)

type limitedController struct {
	web.Controller
	ran *int
}

func (c *limitedController) Filters() web.Filters[*limitedController] {
	return web.Filters[*limitedController]{
		{Before: web.Limit[*limitedController](web.RateLimit{Scope: "plain", Max: 1, Within: 90 * time.Second}, nil), Only: []string{"Index"}},
		{Before: web.Limit(web.RateLimit{Scope: "page", Max: 2, Within: time.Minute}, (*limitedController).tooMany), Only: []string{"Create", "Destroy"}},
		{Before: web.LimitBy(web.RateLimit{Scope: "user", Max: 1, Within: time.Minute}, (*limitedController).user, nil), Only: []string{"Show"}},
	}
}

func (c *limitedController) tooMany(context.Context) (web.Response, error) {
	if c.Request.FormValue("email") == "forgot" {
		return nil, nil //nolint:nilnil // A mistake that must not let the action run.
	}
	return web.RenderText("slow down "+c.Request.FormValue("email"), 429), nil
}

var errNoUser = errors.New("user lookup failed")

func (c *limitedController) user(context.Context) (string, error) {
	user := c.Request.URL.Query().Get("user")
	if user == "broken" {
		return "", errNoUser
	}
	return user, nil
}

func (c *limitedController) act(context.Context) (web.Response, error) {
	*c.ran++
	return web.RenderText("ok", 200), nil
}

func limitedClient(t *testing.T, counter web.Counter) (*webtest.Session, *int) {
	t.Helper()
	ran := new(int)
	act := (*limitedController).act
	mux := http.NewServeMux()
	web.NewRoutes(mux).Resources("limited", "id", web.BindActions(limitedController{Controller: web.Controller{Limits: counter}, ran: ran},
		web.Methods[*limitedController]{Index: act, Create: act, Destroy: act, Show: act}))
	return webtest.New(t, mux, "http://shop.example"), ran
}

func TestLimitFilters(t *testing.T) {
	t.Parallel()
	client, ran := limitedClient(t, memory.NewCounters(1<<16))
	client.Get("/limited", 200)
	refused := client.Get("/limited", 429)
	if got := refused.Header().Get("Retry-After"); got != "90" || refused.Body.String() != "Try again later.\n" {
		t.Error(got, refused.Body)
	}
	// Create and Destroy share a scope, so they share a count.
	form := url.Values{"email": {"ana@example.com"}}
	client.Post("/limited", form, 200)
	client.Do(httptest.NewRequestWithContext(t.Context(), http.MethodDelete, "/limited/1", http.NoBody), 200)
	page := client.Post("/limited", form, 429)
	if page.Body.String() != "slow down ana@example.com" || page.Header().Get("Retry-After") != "" {
		t.Error(page.Header(), page.Body)
	}
	client.Post("/limited", url.Values{"email": {"forgot"}}, 500)
	client.Get("/limited/1?user=ana", 200)
	client.Get("/limited/1?user=ana", 429)
	client.Get("/limited/1?user=bo", 200)
	// Visitors without a key can't lock each other out.
	client.Get("/limited/1", 200)
	client.Get("/limited/1", 200)
	if *ran != 7 {
		t.Error("actions ran", *ran)
	}
	client.Get("/limited/1?user=broken", 500)
	r := httptest.NewRequestWithContext(t.Context(), http.MethodGet, "/limited", http.NoBody)
	r.RemoteAddr = ""
	client.Do(r, 500)
	if *ran != 7 {
		t.Error("ran without an address")
	}
}

func TestLimitNeedsCounter(t *testing.T) {
	t.Parallel()
	client, ran := limitedClient(t, nil)
	client.Get("/limited", 500)
	if *ran != 0 {
		t.Error("ran without a counter")
	}
	valid := web.RateLimit{Scope: "x", Max: 1, Within: time.Minute}
	key := (*limitedController).user
	for name, declare := range map[string]func(){
		"scope": func() { web.LimitBy(web.RateLimit{Max: 1, Within: time.Minute}, key, nil) },
		"max":   func() { web.LimitBy(web.RateLimit{Scope: "x", Within: time.Minute}, key, nil) },
		"time":  func() { web.LimitBy(web.RateLimit{Scope: "x", Max: 1}, key, nil) },
		"key":   func() { web.LimitBy[*limitedController](valid, nil, nil) },
	} {
		t.Run(name, func(t *testing.T) {
			defer func() {
				if recover() == nil {
					t.Error("accepted")
				}
			}()
			declare()
		})
	}
}
