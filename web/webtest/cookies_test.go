package webtest_test

import (
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"testing"

	"github.com/mbriggs/grail/internal/testcases"
	"github.com/mbriggs/grail/web/webtest"
)

func TestSessionCookies(t *testing.T) {
	t.Parallel()
	client := webtest.New(t, http.NotFoundHandler(), "https://shop.example")
	client.SetCookie(&http.Cookie{Name: "socket", Value: "1", Path: "/stock room", Secure: true}) // #nosec G124 -- Only the scope matters.
	client.SetCookie(&http.Cookie{Name: "admin", Value: "2", Path: "/admin"})                     // #nosec G124 -- Only the scope matters.
	for _, path := range []string{"/stock%20room", "/stock%20room?id=7", "/stock%20room/live"} {
		if got := client.Cookies(path); len(got) != 1 || got[0].Name != "socket" || got[0].Value != "1" {
			t.Errorf("%s: %v", path, got)
		}
	}
	if got := client.Cookies("/"); len(got) != 0 {
		t.Error(got)
	}
	plain := webtest.New(t, http.NotFoundHandler(), "http://shop.example")
	plain.SetCookie(&http.Cookie{Name: "socket", Value: "1", Secure: true}) // #nosec G124 -- Only Secure matters.
	if got := plain.Cookies("/"); len(got) != 0 {
		t.Error("sent a secure cookie over HTTP", got)
	}
}

func TestCookie(t *testing.T) {
	w := httptest.NewRecorder()
	for _, header := range []string{"theme=dark", "session=; Max-Age=0; HttpOnly", "cart=private-1; Path=/", "cart=private-2; Path=/shop"} {
		w.Header().Add("Set-Cookie", header)
	}
	if name := os.Getenv("GRAIL_COOKIE_CHILD"); name != "" {
		webtest.Cookie(t, w, name)
		return
	}
	if c := webtest.Cookie(t, w, "session"); c.MaxAge >= 0 || !c.HttpOnly {
		t.Fatal(c)
	}
	for name, want := range map[string]string{"cart": "more than once", "missing": "does not set"} {
		cmd := testcases.Reexec(t.Context(), "-test.run=^TestCookie$")
		cmd.Env = append(os.Environ(), "GRAIL_COOKIE_CHILD="+name)
		out, err := cmd.CombinedOutput()
		if err == nil || !strings.Contains(string(out), want) || strings.Contains(string(out), "private-") {
			t.Fatalf("%s: %v\n%s", name, err, out)
		}
	}
}
