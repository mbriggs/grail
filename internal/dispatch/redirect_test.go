package dispatch_test

import (
	"context"
	"fmt"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"os/exec"
	"strings"
	"testing"
	"time"

	"grail/internal/dispatch"
	"grail/web"
)

var rejected = []string{
	"", "products", "../products", "https://shop.test/products", "//shop.test", "///other.test",
	`/\other.test`, "/%5cother.test", "/%2Fother.test", "/../x", "/a/%2e%2E//other.test",
	"/x\r\nX-Test: yes", "/x%0D%0AX-Test:yes", "/x?y=%00", "/x#%7f", "/x\t", "/%", "/%ff",
}

func TestRedirect(t *testing.T) {
	for _, target := range rejected {
		w := httptest.NewRecorder()
		r := httptest.NewRequest("POST", "https://shop.test/", nil)
		err := dispatch.Send(r.Context(), w, func(out http.ResponseWriter) error {
			out.Header().Add("Set-Cookie", "notice=created")
			return dispatch.Redirect(out, r, target, 0)
		})
		w.WriteHeader(http.StatusBadRequest)
		if err == nil || w.Code != 400 || len(w.Header()) != 0 || w.Body.Len() != 0 {
			t.Errorf("target %q: %v %v", target, err, w)
		}
	}
	for _, tc := range []struct {
		method       string
		status, want int
	}{
		{"GET", 0, 302}, {"HEAD", 0, 302}, {"POST", 0, 303}, {"PATCH", 0, 303}, {"DELETE", 0, 303}, {"POST", 302, 302}, {"POST", 307, 307}, {"POST", 200, 0},
	} {
		for _, target := range []string{"/", "/products/3?from=%2Ffoo#details", "/a%20b", "/search?q=https%3A%2F%2Fother.test", "/items#part/../section", "/rooms/1?q=a%5Cb", "/items#a%5Cb"} {
			w := httptest.NewRecorder()
			r := httptest.NewRequest(tc.method, "/", nil)
			err := dispatch.Redirect(w, r, target, tc.status)
			if tc.want == 0 {
				if err == nil || w.Header().Get("Location") != "" {
					t.Error("accepted non-redirect status")
				}
			} else if err != nil || w.Code != tc.want || w.Header().Get("Location") != target {
				t.Errorf("%v %s: %v %d %q", tc, target, err, w.Code, w.Header().Get("Location"))
			}
		}
	}
}

func TestBrowserRedirect(t *testing.T) {
	if os.Getenv("GRAIL_PLAYWRIGHT") == "" {
		t.Skip("set GRAIL_PLAYWRIGHT for browser redirects")
	}
	handler, err := web.TrustProxies(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if !web.IsHTTPS(r) {
			http.Error(w, "proxy missing", 500)
			return
		}
		switch r.URL.Path {
		case "/":
			w.Header().Set("Content-Type", "text/html")
			fmt.Fprint(w, "<p>redirect</p>")
		case "/arrived":
			fmt.Fprint(w, r.Method)
		case "/go":
			status := 0
			if r.URL.Query().Has("legacy") {
				status = http.StatusFound
			}
			if err := dispatch.Redirect(w, r, r.URL.Query().Get("to"), status); err != nil {
				http.Error(w, "invalid", 400)
			}
		default:
			http.NotFound(w, r)
		}
	}), "127.0.0.1/32")
	if err != nil {
		t.Fatal(err)
	}
	server := httptest.NewServer(handler)
	defer server.Close()
	ctx, cancel := context.WithTimeout(t.Context(), 30*time.Second)
	defer cancel()
	var targets []string
	for _, s := range rejected {
		targets = append(targets, url.QueryEscape(s))
	}
	if out, err := exec.CommandContext(ctx, "node", "testdata/redirect.mjs", server.URL, strings.Join(targets, "&")).CombinedOutput(); err != nil {
		t.Fatalf("%v: %s", err, out)
	}
}
