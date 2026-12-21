package web_test

import (
	"testing"

	"github.com/mbriggs/grail/examples/campfire/web"
	"github.com/mbriggs/grail/examples/campfire/web/controllers"
	"github.com/mbriggs/grail/internal/testcases"
	"github.com/mbriggs/grail/record/sqlite"
	"github.com/mbriggs/grail/web/webtest"
)

func TestPagePolicy(t *testing.T) {
	db, token, _ := twoReaders(t)
	for _, disabled := range []string{"", "true", "false"} {
		t.Setenv("DISABLE_CONTENT_SECURITY_POLICY", disabled)
		app, err := web.Routes(sqlite.Wrap(db))
		if err != nil {
			t.Fatal(err)
		}
		for _, host := range []string{"campfire.example", "second.example:8443", "campfire.example"} {
			want := "frame-ancestors 'none'; object-src 'none'; base-uri 'self'; script-src " + host + "/assets/; worker-src " + host + "/service-worker.js"
			if disabled == "true" {
				want = ""
			}
			client := webtest.New(t, app, "https://"+host)
			check := func(path string) {
				t.Helper()
				h := client.Get(path, 200).Header()
				if h.Get("X-Frame-Options") != "DENY" || h.Get("X-Content-Type-Options") != "nosniff" {
					t.Fatal(path, h)
				}
				if got := h.Get("Content-Security-Policy"); got != want || h.Get("Content-Security-Policy-Report-Only") != "" {
					t.Fatalf("%s on %s: policy %q, want %q", path, host, got, want)
				}
			}
			check("/session/new")
			client.SetSession(controllers.SessionCookie, token)
			check("/rooms/1")
		}
	}
}

func TestBrowserScriptPolicy(t *testing.T) {
	testcases.Reference(t, "GRAIL_PLAYWRIGHT")
	t.Setenv("DISABLE_CONTENT_SECURITY_POLICY", "")
	db, token, _ := twoReaders(t)
	runRoomBrowser(t, db, "script-policy", token)
}
