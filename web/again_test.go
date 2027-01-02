package web_test

import (
	"context"
	"database/sql"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"testing/fstest"

	"github.com/mbriggs/grail/web"
)

type againController struct {
	web.Controller
	Title   string
	problem string
	gone    *bool
}

var againPage = web.Page("settings/show", (*againController).Show)

func (c *againController) Show(context.Context) (string, error) {
	if *c.gone {
		return "", sql.ErrNoRows
	}
	c.Title = "Settings"
	return c.problem, nil
}

func (c *againController) Update(ctx context.Context) (web.Response, error) {
	c.problem = "Enter a name."
	return againPage.Again(c, ctx, http.StatusUnprocessableEntity)
}

// A rejected form shows the page as its own action sets it up, and no longer shows a page
// that the visitor lost in the meantime.
func TestPageAgain(t *testing.T) {
	t.Parallel()
	gone := false
	c := againController{gone: &gone}
	views, err := web.LoadViews(fstest.MapFS{
		"settings/show.html.grail": {Data: []byte(`<h1>{{ view.Title }}</h1><p>{{ data }}</p>`)},
	}, againPage)
	if err != nil {
		t.Fatal(err)
	}
	c.Views = views
	actions := web.BindActions(c, web.Methods[*againController]{Show: againPage.Run, Update: (*againController).Update}, web.HTMLOnly)
	mux := http.NewServeMux()
	web.NewRoutes(mux).Resource("settings", actions)
	get := func(method string) *httptest.ResponseRecorder {
		w := httptest.NewRecorder()
		mux.ServeHTTP(w, httptest.NewRequestWithContext(t.Context(), method, "/settings", nil))
		return w
	}
	for _, tc := range []struct {
		method, problem string
		status          int
	}{{"PATCH", "Enter a name.", 422}, {"GET", "", 200}} {
		w := get(tc.method)
		if w.Code != tc.status || !strings.Contains(w.Body.String(), "<h1>Settings</h1><p>"+tc.problem+"</p>") {
			t.Errorf("%s: %d %s", tc.method, w.Code, w.Body)
		}
	}
	gone = true
	if w := get("PATCH"); w.Code != http.StatusNotFound || strings.Contains(w.Body.String(), "Settings") {
		t.Errorf("%d %s", w.Code, w.Body)
	}
}
