package actioncable_test

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/coder/websocket"
	"github.com/mbriggs/grail/actioncable"
	"github.com/mbriggs/grail/internal/testcases"
	"github.com/mbriggs/grail/web"
)

func handshake(t *testing.T, server *httptest.Server, headers http.Header, want string) {
	t.Helper()
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()
	ws, res, err := websocket.Dial(ctx, server.URL, &websocket.DialOptions{HTTPHeader: headers, Subprotocols: []string{actioncable.Protocol}})
	if ws != nil {
		defer closeSocket(t, ws)
	}
	if want == "forbidden" {
		if err == nil || res == nil || res.StatusCode != http.StatusForbidden {
			t.Fatalf("%v: expected forbidden, got %v %v", headers, res, err)
		}
		return
	}
	if err != nil {
		t.Fatalf("%v: %v", headers, err)
	}
	c := client{t, ctx, ws}
	f := c.expect(want, "")
	if want == "disconnect" && (f.Reason != "unauthorized" || f.Reconnect == nil || *f.Reconnect) {
		t.Fatal(f)
	}
}

func welcome(*http.Request) (actioncable.Connection, error) { return actioncable.Connection{}, nil }

func TestProxyHandshake(t *testing.T) {
	for _, trusted := range []string{"", "127.0.0.1/32"} {
		h, err := web.TrustProxies(&actioncable.Server{Connect: welcome}, trusted)
		if err != nil {
			t.Fatal(err)
		}
		s := httptest.NewServer(h)
		defer s.Close()
		public := s.URL
		secure := strings.Replace(s.URL, "http:", "https:", 1)
		if trusted != "" {
			public = secure
		}
		for _, origin := range []string{s.URL, secure, "https://other.example"} {
			want := "forbidden"
			if origin == public {
				want = "welcome"
			}
			handshake(t, s, http.Header{"Origin": {origin}, "X-Forwarded-Proto": {"https"}, "X-Forwarded-For": {"192.0.2.10"}, "X-Forwarded-Host": {"other.example"}}, want)
		}
	}
}

func TestRailsOrigins(t *testing.T) {
	root := testcases.Reference(t, "GRAIL_RAILS_ROOT")
	origins := []string{"https://shop.example", "https://staff.example:8443", "https://staff.example", "http://shop.example", "https://outsider.example", "null"}
	data, err := json.Marshal(origins)
	if err != nil {
		t.Fatal(err)
	}
	cmd := testcases.Ruby(t.Context(), "-I"+root+"/actionpack/lib", "-I"+root+"/activesupport/lib", "-I"+root+"/actionview/lib", "-I"+root+"/actioncable/lib", "testdata/origins.rb")
	cmd.Stdin = bytes.NewReader(data)
	out, err := cmd.CombinedOutput()
	var allowed []bool
	if err != nil || json.Unmarshal(out, &allowed) != nil || len(allowed) != len(origins) {
		t.Fatalf("Rails origins: %v %s", err, out)
	}
	s := httptest.NewServer(&actioncable.Server{AllowOrigin: shopOrigin, Connect: welcome})
	defer s.Close()
	for i, origin := range origins {
		want := "forbidden"
		if allowed[i] {
			want = "welcome"
		}
		handshake(t, s, http.Header{"Origin": {origin}}, want)
	}
}

func shopOrigin(origin string) bool {
	return origin == "https://shop.example" || origin == "https://staff.example:8443"
}

func TestClientCredentials(t *testing.T) {
	var browser, native atomic.Int32
	h := &actioncable.Server{
		AllowOrigin: shopOrigin,
		Connect: func(r *http.Request) (actioncable.Connection, error) {
			browser.Add(1)
			if _, err := r.Cookie("session"); err != nil {
				return actioncable.Connection{}, actioncable.ErrUnauthorized
			}
			return welcome(r)
		},
		ConnectNative: func(r *http.Request) (actioncable.Connection, error) {
			native.Add(1)
			if r.Header.Get("Authorization") != "Bearer device" {
				return actioncable.Connection{}, actioncable.ErrUnauthorized
			}
			return welcome(r)
		},
	}
	s := httptest.NewServer(h)
	defer s.Close()
	for _, origins := range [][]string{{""}, {"null"}, {s.URL}, {"https://shop.example", "https://staff.example:8443"}, {"https://elsewhere.example"}} {
		handshake(t, s, http.Header{"Origin": origins, "Authorization": {"Bearer device"}}, "forbidden")
	}
	handshake(t, s, http.Header{"Cookie": {"session=yes"}, "Authorization": {"Bearer device"}}, "forbidden")
	handshake(t, s, http.Header{"Authorization": {"Bearer device"}}, "welcome")
	handshake(t, s, http.Header{}, "disconnect")
	handshake(t, s, http.Header{"Origin": {"https://shop.example"}, "Authorization": {"Bearer device"}}, "disconnect")
	handshake(t, s, http.Header{"Origin": {"https://staff.example:8443"}, "Cookie": {"session=yes"}}, "welcome")
	if browser.Load() != 2 || native.Load() != 2 {
		t.Fatal(browser.Load(), native.Load())
	}
}

func TestOriginPredicateBoundary(t *testing.T) {
	conflict := &actioncable.Server{AllowOrigin: shopOrigin, Origin: "https://shop.example", Connect: welcome}
	req := httptest.NewRequestWithContext(t.Context(), "GET", "https://shop.example/cable", nil)
	req.Header.Set("Origin", conflict.Origin)
	w := httptest.NewRecorder()
	conflict.ServeHTTP(w, req)
	if w.Code != http.StatusServiceUnavailable {
		t.Fatal(w.Code)
	}

	s := httptest.NewServer(&actioncable.Server{AllowOrigin: func(string) bool { return true }, Connect: welcome})
	defer s.Close()
	for _, origin := range []string{"null", "file://app", "https://", "https://user@shop.example", "https://shop.example/", "https://shop.example?", "https://shop.example#", "https://a,b", "https://*.example", "https://shop.example:", "https://shop.example:99999"} {
		handshake(t, s, http.Header{"Origin": {origin}}, "forbidden")
	}
}

// Different ports share browser cookies but have distinct origins.
// grail:cross runs this comparison in all three browser engines.
func TestBrowserCableOrigins(t *testing.T) {
	testcases.Reference(t, "GRAIL_PLAYWRIGHT")
	bundle := railsBundle(t)
	page := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/client.js" {
			http.ServeFile(w, r, bundle)
			return
		}
		w.Header().Set("Content-Type", "text/html")
		_, _ = w.Write([]byte("<!doctype html><title>Shop</title>"))
	})
	shop := httptest.NewServer(page)
	defer shop.Close()
	other := httptest.NewServer(page)
	defer other.Close()
	var calls atomic.Int32
	socket := httptest.NewServer(&actioncable.Server{
		AllowOrigin: func(origin string) bool { return origin == shop.URL },
		Heartbeat:   100 * time.Millisecond,
		Connect: func(r *http.Request) (actioncable.Connection, error) {
			calls.Add(1)
			cookie, err := r.Cookie("session")
			if err != nil || (cookie.Value != "first" && cookie.Value != "second") {
				return actioncable.Connection{}, actioncable.ErrUnauthorized
			}
			return actioncable.Connection{Channels: map[string]actioncable.Subscribe{
				"Orders": func(context.Context, json.RawMessage) (actioncable.Channel, error) {
					return actioncable.Channel{Actions: map[string]actioncable.Action{
						"identity":  func(context.Context, json.RawMessage) (any, error) { return cookie.Value, nil },
						"interrupt": func(context.Context, json.RawMessage) (any, error) { return nil, errors.New("retry") },
					}}, nil
				},
			}}, nil
		},
	})
	defer socket.Close()
	ctx, cancel := context.WithTimeout(t.Context(), 30*time.Second)
	defer cancel()
	cmd := testcases.Node(ctx, "testdata/origins.mjs", shop.URL, other.URL, "ws"+strings.TrimPrefix(socket.URL, "http"))
	if out, err := cmd.CombinedOutput(); err != nil || calls.Load() != 3 {
		t.Fatalf("browser: %v (%d authentications) %s", err, calls.Load(), out)
	}
}

func TestAuthenticationOccupiesBoundedConnectionSlot(t *testing.T) {
	entered := make(chan struct{}, 2)
	expired := make(chan error, 2)
	s := httptest.NewServer(&actioncable.Server{MaxConnections: 1, ConnectTimeout: time.Second, ConnectNative: func(r *http.Request) (actioncable.Connection, error) {
		entered <- struct{}{}
		<-r.Context().Done()
		expired <- r.Context().Err()
		return actioncable.Connection{}, r.Context().Err()
	}})
	defer s.Close()
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()
	opts := &websocket.DialOptions{Subprotocols: []string{actioncable.Protocol}}
	first, _, err := websocket.Dial(ctx, s.URL, opts)
	if err != nil {
		t.Fatal(err)
	}
	defer closeSocket(t, first)
	select {
	case <-entered:
	case <-ctx.Done():
		t.Fatal("connect did not start")
	}
	second, res, err := websocket.Dial(ctx, s.URL, opts)
	if second != nil {
		closeSocket(t, second)
	}
	if err == nil || res == nil || res.StatusCode != http.StatusServiceUnavailable {
		t.Fatal(res, err)
	}
	select {
	case err := <-expired:
		if !errors.Is(err, context.DeadlineExceeded) {
			t.Fatal(err)
		}
	case <-ctx.Done():
		t.Fatal("connect did not expire")
	}
}
