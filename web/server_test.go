package web

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/mbriggs/grail/report"
)

func TestListenAddress(t *testing.T) {
	for _, tc := range []struct{ addr, env, want string }{
		{"", "", "127.0.0.1:3000"},
		{"", ":4000", "127.0.0.1:3000"},
		{"[::1]:0", ":4000", "[::1]:0"},
	} {
		t.Setenv("GRAIL_ADDR", tc.env)
		if got := listenAddress(tc.addr); got != tc.want {
			t.Fatalf("server %q, GRAIL_ADDR %q: got %q, want %q", tc.addr, tc.env, got, tc.want)
		}
	}
}

func TestShutdownDrainsActiveRequest(t *testing.T) {
	ln, err := (&net.ListenConfig{}).Listen(t.Context(), "tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	// serve owns and closes the listener.
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	draining := make(chan struct{})
	// #nosec G112 -- The test requires serve to supply the missing timeouts.
	srv := &http.Server{Handler: http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		cancel()
		select {
		case <-draining:
			if _, writeErr := io.WriteString(w, "finished"); writeErr != nil {
				t.Error(writeErr)
			}
		case <-r.Context().Done():
		}
	})}
	srv.RegisterOnShutdown(func() { close(draining) })
	done := make(chan error, 1)
	socketErr := errors.New("socket drain failed")
	workerErr := errors.New("worker drain failed")
	workerStarted := make(chan struct{})
	go func() {
		done <- serve(ctx, srv, ln, func(ctx context.Context) error {
			select {
			case <-workerStarted:
				return socketErr
			case <-ctx.Done():
				return ctx.Err()
			}
		}, func(context.Context) error { close(workerStarted); return workerErr })
	}()
	client := &http.Client{Timeout: 5 * time.Second}
	req, requestErr := http.NewRequestWithContext(t.Context(), http.MethodGet, "http://"+ln.Addr().String(), nil)
	if requestErr != nil {
		t.Fatal(requestErr)
	}
	resp, err := client.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer func() {
		if closeErr := resp.Body.Close(); closeErr != nil {
			t.Error(closeErr)
		}
	}()
	if b, err := io.ReadAll(resp.Body); err != nil || string(b) != "finished" {
		t.Fatalf("response %q: %v", b, err)
	}
	if err := <-done; !errors.Is(err, socketErr) || !errors.Is(err, workerErr) {
		t.Fatal(err)
	}
	if srv.ReadHeaderTimeout != 5*time.Second || srv.IdleTimeout != time.Minute {
		t.Fatal(srv.ReadHeaderTimeout, srv.IdleTimeout)
	}
}

func TestWithHealth(t *testing.T) {
	next := http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusUnauthorized)
	})
	handler := withHealth(next)
	for _, path := range []string{"/up", "/up.json"} {
		for _, method := range []string{"GET", "HEAD", "POST", "DELETE"} {
			w := httptest.NewRecorder()
			handler.ServeHTTP(w, httptest.NewRequestWithContext(t.Context(), method, path, nil))
			want := http.StatusUnauthorized
			if method == "GET" || method == "HEAD" {
				want = http.StatusOK
			}
			if w.Code != want {
				t.Errorf("%s %s returned %d, want %d", method, path, w.Code, want)
			}
		}
	}
	for _, path := range []string{"/up/", "/up.json/details", "/updates"} {
		w := httptest.NewRecorder()
		handler.ServeHTTP(w, httptest.NewRequestWithContext(t.Context(), "GET", path, nil))
		if w.Code != http.StatusUnauthorized {
			t.Errorf("GET %s bypassed next", path)
		}
	}
}

func TestHealth(t *testing.T) {
	for _, path := range []string{"/up", "/up.json"} {
		var failures []error
		ctx := report.WithSubscriber(t.Context(), "health", func(_ context.Context, e report.Event) {
			failures = append(failures, e.Err)
		})
		w := &interruptedWriter{header: http.Header{}, failure: io.ErrClosedPipe}
		health(w, httptest.NewRequestWithContext(ctx, "GET", path, nil))
		if len(failures) != 1 || !errors.Is(failures[0], io.ErrClosedPipe) {
			t.Fatalf("%s: write failures %v", path, failures)
		}
	}
	for accept, want := range map[string]string{"": "text/html", "application/json": "application/json", "application/jsonp": "text/html", "application/json;q=0": "text/html"} {
		req := httptest.NewRequestWithContext(t.Context(), "GET", "/up", nil)
		req.Header.Set("Accept", accept)
		w := httptest.NewRecorder()
		health(w, req)
		if !strings.HasPrefix(w.Header().Get("Content-Type"), want) || w.Header().Get("Cache-Control") != "no-store" {
			t.Fatal(accept, w.Header())
		}
	}
}

func TestHealthPreferences(t *testing.T) {
	for _, tc := range []struct {
		accept []string
		json   bool
	}{
		{[]string{"*/*, application/json"}, true},
		{[]string{"text/html;q=0, */*"}, true},
		{[]string{"application/*"}, true},
		{[]string{"application/json;q=0.2, */*;q=1"}, false},
		{[]string{"text/html;q=0.2", "application/json;q=0.8"}, true},
		{[]string{"application/json;q=0.2", "text/html;q=0.8"}, false},
		{[]string{"application/json", "text/html"}, true},
		{[]string{"text/html", "application/json"}, false},
		{[]string{`application/json;profile="x,y";q=0.8, text/html;q=0.2`}, true},
		{[]string{`text/html;profile="x,application/json,z"`}, false},
		{[]string{"application/json;q=0, */*"}, false},
		{[]string{"application/json;q=1.2"}, false},
	} {
		r := httptest.NewRequestWithContext(t.Context(), "GET", "/up", nil)
		r.Header["Accept"] = tc.accept
		w := httptest.NewRecorder()
		health(w, r)
		if (w.Header().Get("Content-Type") == "application/json") != tc.json || w.Header().Get("Vary") != "Accept" {
			t.Errorf("%q: %v", tc.accept, w.Header())
		}
	}
}

func TestServePublicListener(t *testing.T) {
	for _, hook := range []bool{false, true} {
		ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
		defer cancel()
		addr := make(chan string, 1)
		//nolint:gosec // Test that Serve installs the default header timeout.
		srv := &http.Server{Addr: "127.0.0.1:0", Handler: withHealth(http.NotFoundHandler()), BaseContext: func(ln net.Listener) context.Context { addr <- ln.Addr().String(); return ctx }}
		done := make(chan error, 1)
		drained := errors.New("drain")
		go func() {
			if hook {
				done <- Serve(ctx, srv, func(context.Context) error { return drained })
			} else {
				done <- Serve(ctx, srv)
			}
		}()
		select {
		case err := <-done:
			t.Fatal(err)
		case <-ctx.Done():
			t.Fatal(ctx.Err())
		case host := <-addr:
			req, err := http.NewRequestWithContext(ctx, "HEAD", "http://"+host+"/up", nil)
			if err != nil {
				t.Fatal(err)
			}
			res, err := http.DefaultClient.Do(req)
			if err != nil {
				t.Fatal(err)
			}
			data, err := io.ReadAll(res.Body)
			if closeErr := res.Body.Close(); closeErr != nil {
				t.Fatal(closeErr)
			}
			if err != nil || len(data) != 0 || res.StatusCode != 200 {
				t.Fatal(res.Status, data, err)
			}
		}
		cancel()
		err := <-done
		if hook && !errors.Is(err, drained) || !hook && err != nil {
			t.Fatal(err)
		}
		if srv.ReadHeaderTimeout != 5*time.Second || srv.IdleTimeout != time.Minute {
			t.Fatal("missing server deadlines")
		}
	}
}

// A hijacked connection outlives http.Server.Shutdown, so its handler registers
// how to close it.
func TestOnShutdown(t *testing.T) {
	ln, err := (&net.ListenConfig{}).Listen(t.Context(), "tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	failed := errors.New("socket drain failed")
	type baseKey struct{}
	ran := make(chan string, 4)
	var accepted context.Context //nolint:containedctx // Stands in for a late handler.
	// #nosec G112 -- The test requires serve to supply the missing timeouts.
	srv := &http.Server{
		BaseContext: func(net.Listener) context.Context { return context.WithValue(context.Background(), baseKey{}, true) },
		Handler: http.HandlerFunc(func(_ http.ResponseWriter, r *http.Request) {
			accepted = context.WithoutCancel(r.Context()) //nolint:fatcontext // The server handles one request.
			for range 2 {
				if !OnShutdown(r.Context(), //nolint:contextcheck // The hook outlives its request.
					"sockets", func(context.Context) error { ran <- "sockets"; return failed }) || r.Context().Value(baseKey{}) == nil {
					t.Error("not registered")
				}
			}
		}),
	}
	done := make(chan error, 1)
	go func() { done <- serve(ctx, srv, ln) }()
	response, err := http.Get("http://" + ln.Addr().String()) //nolint:noctx // The server stops first.
	if err != nil {
		t.Fatal(err)
	}
	if err := response.Body.Close(); err != nil {
		t.Error(err)
	}
	cancel()
	if err := <-done; !errors.Is(err, failed) {
		t.Fatal("did not wait for the hook", err)
	}
	OnShutdown(accepted, "late", func(context.Context) error { ran <- "late"; return nil })
	if first, second := <-ran, <-ran; first != "sockets" || second != "late" || len(ran) != 0 {
		t.Fatal(first, second, len(ran))
	}
	if OnShutdown(t.Context(), "x", nil) {
		t.Error("registered without a server")
	}
}

// A request accepted before shutdown can reach its handler after the hooks ran.
func TestLateShutdownHook(t *testing.T) {
	ln, err := (&net.ListenConfig{}).Listen(t.Context(), "tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	entered, finished := make(chan struct{}), false
	failed := errors.New("late drain failed")
	// #nosec G112 -- The test requires serve to supply the missing timeouts.
	srv := &http.Server{Handler: http.HandlerFunc(func(_ http.ResponseWriter, r *http.Request) {
		close(entered)
		hooks, _ := r.Context().Value(shutdownKey{}).(*shutdownHooks)
		for collected := false; !collected; {
			hooks.mu.Lock()
			collected = hooks.late != nil
			hooks.mu.Unlock()
			time.Sleep(time.Millisecond)
		}
		OnShutdown(r.Context(), "sockets", func(context.Context) error { finished = true; return failed }) //nolint:contextcheck // The hook outlives its request.
		if !finished {
			t.Error("accepted new work before the hook ran")
		}
	})}
	done := make(chan error, 1)
	go func() { done <- serve(ctx, srv, ln) }()
	requested := make(chan error, 1)
	go func() {
		response, err := http.Get("http://" + ln.Addr().String()) //nolint:noctx // The server stops first.
		if err == nil {
			err = response.Body.Close()
		}
		requested <- err
	}()
	<-entered
	cancel()
	if err := <-done; !errors.Is(err, failed) {
		t.Fatal("did not wait for the late hook", err)
	}
	if err := <-requested; err != nil {
		t.Error(err)
	}
}

// Shutdown cancels a request that outlasts the drain, even if its handler never read the
// body. Otherwise a query that waits for a silent database keeps its connection.
func TestServeCancelsAbandonedRequest(t *testing.T) {
	t.Parallel()
	for _, custom := range []bool{false, true} {
		t.Run(fmt.Sprint(custom), func(t *testing.T) {
			t.Parallel()
			ctx, stop := context.WithCancel(t.Context())
			defer stop()
			started, canceled := make(chan struct{}), make(chan struct{})
			srv := &http.Server{ReadHeaderTimeout: time.Second, Handler: http.HandlerFunc(func(_ http.ResponseWriter, r *http.Request) {
				close(started)
				<-r.Context().Done()
				close(canceled)
			})}
			if custom {
				srv.BaseContext = func(net.Listener) context.Context { return context.WithoutCancel(ctx) }
			}
			ln, err := new(net.ListenConfig).Listen(t.Context(), "tcp", "127.0.0.1:0")
			if err != nil {
				t.Fatal(err)
			}
			done := make(chan error, 1)
			go func() { done <- serve(ctx, srv, ln) }()
			client, err := new(net.Dialer).DialContext(t.Context(), "tcp", ln.Addr().String())
			if err != nil {
				t.Fatal(err)
			}
			defer func() { _ = client.Close() }()
			if _, err := io.WriteString(client, "POST / HTTP/1.1\r\nHost: example.org\r\nContent-Length: 10\r\n\r\nhalf"); err != nil {
				t.Fatal(err)
			}
			<-started
			stop()
			if err := <-done; !errors.Is(err, context.DeadlineExceeded) {
				t.Error(err)
			}
			select {
			case <-canceled:
			case <-time.After(5 * time.Second):
				t.Fatal("the request goes on after Serve returned")
			}
			time.Sleep(time.Second) // net/http lingers on a body that wasn't read.
		})
	}
}
