package web_test

import (
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/mbriggs/grail/examples/campfire/internal/testapp"
	"github.com/mbriggs/grail/examples/campfire/web"
	"github.com/mbriggs/grail/examples/campfire/web/internal/controllertest"
	"github.com/mbriggs/grail/record/sqlite"
)

func TestUpgradePage(t *testing.T) {
	t.Setenv("APP_VERSION", "release")
	t.Setenv("GIT_REVISION", "abc123")
	db := testapp.Database(t)
	app, err := web.Routes(sqlite.Wrap(db))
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
		r := httptest.NewRequestWithContext(t.Context(), "GET", tc.path, nil)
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

func TestUpgradePreview(t *testing.T) {
	t.Parallel()
	db, _, _ := twoReaders(t)
	app, err := web.Routes(sqlite.Wrap(db))
	if err != nil {
		t.Fatal(err)
	}
	const old = "Mozilla/5.0 (iPhone; CPU iPhone OS 16_0 like Mac OS X) AppleWebKit/605.1.15 Version/16.0 Mobile/15E148 Safari/604.1 "
	for suffix, title := range map[string]string{
		"facebookexternalhit/1.1 Twitterbot/1.0":   "Campfire",
		"FACEBOOKEXTERNALHIT/1.1 twitterbot/1.0":   "Campfire",
		"Twitterbot/1.0":                           "Unsupported browser",
		"facebookexternalhit/1.1":                  "Unsupported browser",
		"(facebookexternalhit/1.1 Twitterbot/1.0)": "Sign in",
	} {
		r := httptest.NewRequestWithContext(t.Context(), "GET", "/session/new", nil)
		r.Header.Set("User-Agent", old+suffix)
		w := httptest.NewRecorder()
		app.ServeHTTP(w, r)
		body := w.Body.String()
		if w.Code != 200 || !strings.Contains(body, "<title>"+title+"</title>") || strings.Contains(body, "Upgrade to a supported web browser") != (title != "Sign in") {
			t.Errorf("%q: expected %q, got %d: %.250s", suffix, title, w.Code, body)
		}
	}
}

const edgePhone = "Mozilla/5.0 (iPhone; CPU iPhone OS 18_1 like Mac OS X) AppleWebKit/605.1.15 (KHTML, like Gecko) EdgiOS/130.0 Mobile/15E148 Safari/605.1.15"

func TestInstallHelp(t *testing.T) {
	t.Parallel()
	db, token, _ := twoReaders(t)
	app, err := web.Routes(sqlite.Wrap(db))
	if err != nil {
		t.Fatal(err)
	}
	client := signedIn(t, app, token)
	const edge = "Mozilla/5.0 (Windows NT 10.0; Win64; x64) AppleWebKit/537.36 (KHTML, like Gecko) Chrome/70.0.3538.102 Safari/537.36 Edge/18.18363"
	for _, tc := range []struct{ agent, want string }{
		{edge, "install-edge.svg"},
		{edgePhone, "Edge for iPhone"},
		{"Chrome/130 Safari/537.36 Edg/130", "install-edge.svg"},
		{"Android Firefox/130", "menu-dots-vertical.svg"},
		{"Mozilla/5.0 (X11; Linux x86_64) AppleWebKit/537.36 Chrome/137.0 Safari/537.36 OPR/117.0", "Some platforms require"},
		{"Macintosh AppleWebKit/605 Version/18 Safari/605", "Add to Dock"},
		{"iPhone AppleWebKit/605 Version/18 Safari/605", "Safari for iPhone"},
		{"iPhone AppleWebKit/605 CriOS/140 Mobile Safari/605", "Chrome for iPhone"},
		{"iPad AppleWebKit/605 Version/18 Safari/605", "Safari for iPad"},
		{"unknown", "Some platforms require"},
		{"Firefox/130", ""},
		{"Chrome/130 Safari/537.36", ""},
	} {
		req := httptest.NewRequestWithContext(t.Context(), "GET", "/users/me/profile", nil)
		req.Header.Set("User-Agent", tc.agent)
		body := controllertest.Unversioned(client.Do(req, 200).Body.String())
		if !strings.Contains(body, tc.want) || strings.Contains(body, "pwa__instructions") != (tc.want != "") {
			t.Errorf("%s: expected install help %q", tc.agent, tc.want)
		}
	}
}

func TestNotificationHelp(t *testing.T) {
	configurePush(t)
	db, token, _ := twoReaders(t)
	app, err := web.Routes(sqlite.Wrap(db))
	if err != nil {
		t.Fatal(err)
	}
	client := signedIn(t, app, token)
	for _, tc := range []struct{ agent, site, system string }{
		{"Android 14 Mobile Firefox/131.0", "site information", "Android"},
		{"Mozilla/5.0 (X11; Linux x86_64; rv:137.0) Gecko/20100101 Firefox/137.0", "Permissions", "Linux"},
		{"Mozilla/5.0 (X11; CrOS x86_64 16093.74.0) AppleWebKit/537.36 Chrome/137.0 Safari/537.36", "Site settings", "ChromeOS"},
		{"Linux Android 14 Chrome/141.0 Mobile Safari/537.36", "Web apps", "Android"},
		{"Windows NT 10.0 Firefox/131.0", "Permissions", "Windows"},
		{"Windows NT 10.0 Chrome/141.0 Safari/537.36", "Site settings", "Windows"},
		{"Windows NT 10.0 Chrome/141.0 Safari/537.36 Edg/141", "Permissions for this site", "Windows"},
		{"Macintosh AppleWebKit/605 Version/18 Safari/605", "Websites", "macOS"},
		{edgePhone, "Add to Home Screen", "iPhone"},
		{"iPhone AppleWebKit/605 Version/18 Safari/605", "Add to Home Screen", "iPhone"},
		{"iPhone AppleWebKit/605 CriOS/140 Mobile Safari/605", "Add to Home Screen", "iPhone"},
	} {
		req := httptest.NewRequestWithContext(t.Context(), "GET", "/rooms/1", nil)
		req.Header.Set("User-Agent", tc.agent)
		_, help, found := strings.Cut(client.Do(req, 200).Body.String(), `id="notification-help"`)
		help, _, _ = strings.Cut(help, "</dialog>")
		if !found || !strings.Contains(help, "<ol>") || !strings.Contains(help, tc.site) || !strings.Contains(help, "Check your "+tc.system+" settings") {
			t.Errorf("missing browser or system instructions for %s", tc.agent)
		}
	}
}
