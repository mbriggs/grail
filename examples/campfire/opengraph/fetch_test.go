package opengraph

import (
	"context"
	"errors"
	"io"
	"net/http"
	"net/netip"
	"strings"
	"testing"
	"testing/synctest"
	"time"

	"github.com/mbriggs/grail/publichttp"
)

type fixture func(*http.Request) *http.Response

func (f fixture) RoundTrip(r *http.Request) (*http.Response, error) {
	return f(r), nil
}

func (fixture) Resolve(_ context.Context, host string) (netip.Addr, error) {
	if host == "news.example" {
		return netip.MustParseAddr("8.8.8.8"), nil
	}
	return netip.Addr{}, errors.New("blocked")
}

func response(kind, body string) *http.Response {
	return &http.Response{StatusCode: 200, Header: http.Header{"Content-Type": {kind}}, Body: io.NopCloser(strings.NewReader(body)), ContentLength: -1}
}

const tags = `<meta name="og:title" content="first"><meta property="og:title" content="&#x3c;img src=x&#x3e;Hey!">
<meta name="og:description" content="Hello<script>world</script> 🐦">
<meta property="og:url" content="https://news.example/article">
<meta property="og:image" content="https://img.example/photo">`

type brokenBody struct{ io.Reader }

func (brokenBody) Close() error { return io.ErrUnexpectedEOF }

func TestPreviewCloseFailure(t *testing.T) {
	client := &http.Client{Transport: fixture(func(r *http.Request) *http.Response {
		kind := "text/html"
		if r.Method == "HEAD" {
			kind = "image/png; charset=binary"
		}
		res := response(kind, tags)
		res.Body = brokenBody{res.Body}
		return res
	})}
	const url = "https://news.example/article"
	if got := page(t.Context(), client, url); got != (Preview{}) {
		t.Fatal("incomplete document published", got)
	}
	if image(t.Context(), client, url) {
		t.Fatal("incomplete image accepted")
	}
}

func TestPreview(t *testing.T) {
	for _, host := range []string{"x.com", "twitter.com", "www.x.com", "www.twitter.com", "news.example"} {
		raw := "https://" + host + "/person/status/123"
		target := raw
		if host != "news.example" {
			target = "https://fxtwitter.com/person/status/123"
		}
		calls := 0
		p := fetch(t.Context(), raw, fixture(func(r *http.Request) *http.Response {
			calls++
			switch {
			case calls == 1 && r.Method == "GET" && r.URL.String() == target:
				return response("text/html; charset=utf-8", tags)
			case calls == 2 && r.Method == "HEAD" && r.URL.String() == "https://img.example/photo":
				return response("IMAGE/PNG", "")
			default:
				t.Fatalf("request %d %v", calls, r)
			}
			return nil
		}))
		if p == nil || *p != (Preview{"Hey!", "Helloworld 🐦", "https://news.example/article", "https://img.example/photo"}) {
			t.Fatalf("%s: %+v", host, p)
		}
	}
	const raw = "https://x.com/"
	p := fetch(t.Context(), raw, fixture(func(r *http.Request) *http.Response {
		if r.Method == "HEAD" {
			return response("image/svg+xml", "")
		}
		if r.URL.String() != raw {
			t.Fatal(r.URL)
		}
		return response("text/html", strings.ReplaceAll(tags, "news.example", "private.example"))
	}))
	if p == nil || p.URL != raw || p.Image != "" {
		t.Fatal(p)
	}
}

func TestPreviewBounds(t *testing.T) {
	const raw = "https://news.example/page"
	for _, input := range []string{"file:///etc/passwd", "", raw + ".zip?size=2", "http:foo", "https://me@news.example/"} {
		fetch(t.Context(), input, fixture(func(*http.Request) *http.Response { t.Fatal(input); return nil }))
	}
	for _, tc := range []struct{ kind, body string }{
		{"text/plain", tags},
		{"text/html", ""},
		{"text/html", `<html><head></head></html>`},
		{"text/html", `<meta property="og:title" content="<img src=x>"><meta property="og:description" content="<img src=x>">`},
		{"text/html", strings.Replace(tags, "Hey!", "", 1)},
		{"text/html", tags + strings.Repeat(" ", maxBody)},
	} {
		if p := fetch(t.Context(), raw, fixture(func(*http.Request) *http.Response { return response(tc.kind, tc.body) })); p != nil {
			t.Fatal(p)
		}
	}
	calls := 0
	p := fetch(t.Context(), raw, fixture(func(*http.Request) *http.Response {
		calls++
		res := response("text/html", tags)
		res.StatusCode = 302
		res.Header.Set("Location", raw)
		return res
	}))
	if p != nil || calls != 10 {
		t.Fatal(p, calls)
	}
}

func TestPreviewDeadline(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		start := time.Now()
		p := fetch(t.Context(), "https://news.example", fixture(func(r *http.Request) *http.Response {
			if r.Method == "GET" {
				time.Sleep(6 * time.Second)
				return response("text/html", tags)
			}
			<-r.Context().Done()
			return response("image/png", "")
		}))
		if p != nil || time.Since(start) != 10*time.Second {
			t.Fatal(p, time.Since(start))
		}
	})
}

func TestPreviewResponseLimits(t *testing.T) {
	const raw = "https://news.example/page"
	for _, tc := range []struct {
		status int
		length int64
		ok     bool
	}{
		{200, maxBody, true}, {200, maxBody + 1, false}, {403, 0, false},
	} {
		p := fetch(t.Context(), raw, fixture(func(r *http.Request) *http.Response {
			if r.Method == "HEAD" {
				return response("image/png", "")
			}
			res := response("text/html", tags)
			res.StatusCode = tc.status
			res.ContentLength = tc.length
			return res
		}))
		if (p != nil) != tc.ok {
			t.Fatalf("%+v got %v", tc, p)
		}
	}
	// Enforce the read limit independently of the advertised size.
	oversized := tags + strings.Repeat(" ", maxBody-len(tags)+1)
	for _, length := range []int64{-1, 1, maxBody} {
		p := fetch(t.Context(), raw, fixture(func(r *http.Request) *http.Response {
			if r.Method != "GET" {
				t.Fatal("requested image for oversized page")
			}
			res := response("text/html", oversized)
			res.ContentLength = length
			return res
		}))
		if p != nil {
			t.Errorf("accepted oversized body with content length %d", length)
		}
	}
	// The final byte matters even when the server omits Content-Length.
	input := tags + strings.Repeat(" ", maxBody-len(tags))
	p := fetch(t.Context(), raw, fixture(func(r *http.Request) *http.Response {
		if r.Method == "HEAD" {
			return response("image/png", "")
		}
		return response("text/html", input)
	}))
	if p == nil {
		t.Fatal("rejected exact limit")
	}
}

func TestRedirectTargets(t *testing.T) {
	for _, to := range []string{"https://other.example/page", "file:///bad", "/relative", ""} {
		calls := 0
		p := fetch(t.Context(), "https://news.example", fixture(func(r *http.Request) *http.Response {
			calls++
			if calls == 1 {
				res := response("text/html", "")
				res.StatusCode = 301
				res.Header.Set("Location", to)
				return res
			}
			want := to
			if to == "/relative" {
				want = "https://news.example/relative"
			}
			if calls != 2 || r.URL.String() != want || r.Method != "GET" {
				t.Fatal(r)
			}
			return response("text/html", strings.Replace(tags, "https://img.example/photo", "/relative", 1))
		}))
		if to == "https://other.example/page" || to == "/relative" {
			if p == nil || p.Image != "" || calls != 2 {
				t.Fatal(p, calls)
			}
		} else if p != nil || calls != 1 {
			t.Fatal(to, p, calls)
		}
	}
}

func TestPreviewRedirectDeadline(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		start := time.Now()
		calls := 0
		const raw = "https://news.example/"
		p := fetch(t.Context(), raw, fixture(func(r *http.Request) *http.Response {
			calls++
			select {
			case <-r.Context().Done():
				return response("text/html", "")
			case <-time.After(3 * time.Second):
				res := response("text/html", "")
				res.StatusCode = 302
				res.Header.Set("Location", raw)
				return res
			}
		}))
		if p != nil || calls != 4 || time.Since(start) != 10*time.Second {
			t.Fatal(p, calls, time.Since(start))
		}
	})
}

func TestPreviewDNSDeadline(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		start := time.Now()
		tr := publichttp.Transport{LookupNetIP: func(ctx context.Context, network, host string) ([]netip.Addr, error) {
			<-ctx.Done()
			return nil, ctx.Err()
		}}
		if p := fetch(t.Context(), "https://news.example", tr); p != nil || time.Since(start) != 10*time.Second {
			t.Fatal(p, time.Since(start))
		}
	})
}
