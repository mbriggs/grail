package web_test

import (
	"net/http/httptest"
	"os"
	"strings"
	"testing"

	"github.com/mbriggs/grail/examples/once/web"
	"github.com/mbriggs/grail/testdb"
)

func TestUpgradePage(t *testing.T) {
	t.Setenv("APP_VERSION", "release")
	t.Setenv("GIT_REVISION", "abc123")
	db := testdb.SQLite(t, os.DirFS("../db/migrate"))
	app, err := web.Routes(db)
	if err != nil {
		t.Fatal(err)
	}
	const old = "Mozilla/5.0 (Windows NT 10.0; Win64; x64; rv:109.0) Gecko/20100101 Firefox/114.0"
	const modern = "Mozilla/5.0 (Macintosh; Intel Mac OS X 10_15_7) AppleWebKit/605.1.15 (KHTML, like Gecko) Version/17.2 Safari/605.1.15"
	const opera = "Mozilla/5.0 (X11) AppleWebKit/537.36 Chrome/118 Safari/537.36 OPR/"
	for _, tc := range []struct {
		path, agent string
		status      int
		upgrade     bool
	}{
		{"/session/new", old, 200, true},
		{"/session/new", modern, 302, false},
		{"/session/new", opera + "104", 302, false},
		{"/session/new", opera + "103", 200, true},
		{"/account/edit", old, 302, false},
		{"/first_run", old, 200, true},
		{"/assets/chrome.svg", old, 200, false},
		{"/session/new", "", 302, false},
	} {
		r := httptest.NewRequest("GET", tc.path, nil)
		r.Header.Set("User-Agent", tc.agent)
		w := httptest.NewRecorder()
		app.ServeHTTP(w, r)
		if w.Code != tc.status || strings.Contains(w.Body.String(), "Upgrade to a supported web browser") != tc.upgrade {
			t.Errorf("%s %q: %d %s", tc.path, tc.agent, w.Code, w.Header().Get("Location"))
		}
		if tc.path == "/account/edit" && !strings.HasPrefix(w.Header().Get("Location"), "/session/new?return_to=") {
			t.Fatal("guest did not reach sign-in")
		}
		if (tc.upgrade || tc.status == 302) && (w.Header().Get("X-Version") != "release" || w.Header().Get("X-Rev") != "abc123") {
			t.Fatal("version headers missing")
		}
		if tc.upgrade && (w.Header().Get("Cache-Control") != "no-store" || !strings.Contains(w.Body.String(), "104+")) {
			t.Fatal("cache policy or Opera minimum")
		}
	}
}
