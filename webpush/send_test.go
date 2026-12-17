package webpush

import (
	"context"
	"crypto/tls"
	"crypto/x509"
	"errors"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"net/netip"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

func TestPinnedPush(t *testing.T) {
	t.Setenv("HTTPS_PROXY", "http://invalid.example:8080")
	s, err := New(privateKey, "https://app.example/contact")
	if err != nil {
		t.Fatal(err)
	}
	var calls, dials atomic.Int32
	server := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls.Add(1)
		body, err := io.ReadAll(r.Body)
		if err != nil || len(body) < 103 || r.Host != "example.com" || r.TLS.ServerName != "example.com" || r.Method != "POST" || r.Header.Get("Content-Encoding") != "aes128gcm" || r.Header.Get("TTL") != "2419200" {
			t.Error("wrong delivery", err)
		}
		switch r.URL.Path {
		case "/missing":
			w.WriteHeader(404)
		case "/limited":
			http.Error(w, "secret", 429)
		case "/gone":
			w.WriteHeader(410)
		case "/redirect":
			http.Redirect(w, r, "https://example.com/secret", 307)
		case "/failure":
			http.Error(w, "secret", 503)
		default:
			w.WriteHeader(201)
		}
	}))
	defer server.Close()
	roots := x509.NewCertPool()
	roots.AddCert(server.Certificate())
	first, second := netip.MustParseAddr("192.0.2.1"), netip.MustParseAddr("2001:db8::2")
	s.connections.dial = func(ctx context.Context, network, addr string) (net.Conn, error) {
		want := "192.0.2.1:443"
		if dials.Add(1) > 1 {
			want = "[2001:db8::2]:443"
		}
		if addr != want {
			t.Errorf("dial %q want %q", addr, want)
		}
		return (&net.Dialer{}).DialContext(ctx, network, server.Listener.Addr().String())
	}
	for _, ip := range []netip.Addr{first, second} {
		tr := s.connections.transport(ip)
		tr.TLSClientConfig = &tls.Config{RootCAs: roots}
		defer tr.CloseIdleConnections()
	}
	send := func(path string, ip netip.Addr) error {
		req, err := s.Request(t.Context(), "https://example.com/"+path+"?secret", browserKey, authKey, []byte("hello"))
		if err != nil {
			t.Fatal(err)
		}
		return s.Send(req, ip)
	}
	for _, ip := range []netip.Addr{first, first, second} {
		if err := send("ok", ip); err != nil {
			t.Fatal(err)
		}
	}
	if err := send("gone", second); !errors.Is(err, ErrExpired) {
		t.Fatal(err)
	}
	for _, path := range []string{"failure", "redirect"} {
		if err := send(path, second); err == nil || strings.Contains(err.Error(), "secret") || errors.Is(err, ErrExpired) {
			t.Fatal(path, err)
		}
	}
	for path, status := range map[string]StatusError{"missing": 404, "limited": 429} {
		if err := send(path, second); !errors.Is(err, status) || strings.Contains(err.Error(), "secret") || errors.Is(err, ErrExpired) {
			t.Fatal(path, err)
		}
	}
	if calls.Load() != 8 || dials.Load() != 2 {
		t.Fatal(calls.Load(), dials.Load())
	}
}

// Hold every response until a full Campfire delivery group is in flight.
// Sequential requests can hide a pool that discards most connections.
func TestPushBursts(t *testing.T) {
	const width = 10
	ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
	defer cancel()
	ready := [2]chan struct{}{make(chan struct{}), make(chan struct{})}
	var requests atomic.Int32
	send, dials := pushService(t, func(w http.ResponseWriter, r *http.Request) {
		n := requests.Add(1)
		if n > 2*width {
			t.Error("duplicate delivery")
			return
		}
		batch := ready[(n-1)/width]
		if n%width == 0 {
			close(batch)
		}
		select {
		case <-batch:
			w.WriteHeader(http.StatusCreated)
		case <-ctx.Done():
			t.Error(ctx.Err())
		}
	})
	for range ready {
		var group sync.WaitGroup
		for range width {
			group.Go(func() {
				if err := send(ctx, "example.com"); err != nil {
					t.Error(err)
				}
			})
		}
		group.Wait()
	}
	if requests.Load() != 2*width || dials.Load() != width {
		t.Fatalf("%d requests across %d connections, want %d across %d", requests.Load(), dials.Load(), 2*width, width)
	}
}

func TestPushLostReply(t *testing.T) {
	var requests atomic.Int32
	send, dials := pushService(t, func(w http.ResponseWriter, r *http.Request) {
		if requests.Add(1) != 2 {
			// Drop the response after reading the notification, first
			// on a fresh connection and then on a reused one.
			panic(http.ErrAbortHandler)
		}
		w.WriteHeader(http.StatusCreated)
	})
	for i := 1; i <= 3; i++ {
		err := send(t.Context(), "example.com")
		if (err == nil) != (i == 2) || errors.Is(err, ErrExpired) || requests.Load() != int32(i) {
			t.Fatalf("delivery %d, received %d: %v", i, requests.Load(), err)
		}
	}
	if dials.Load() != 2 {
		t.Fatalf("got %d connections, want 2", dials.Load())
	}
}

// An approved IP alone cannot authorize another host on a warm pool.
func TestPushHostIsolation(t *testing.T) {
	var requests atomic.Int32
	send, dials := pushService(t, func(w http.ResponseWriter, r *http.Request) {
		requests.Add(1)
		w.WriteHeader(http.StatusCreated)
	})
	ctx := t.Context()
	if err := send(ctx, "example.com"); err != nil {
		t.Fatal(err)
	}
	if err := send(ctx, "wrong.example"); err == nil || errors.Is(err, ErrExpired) {
		t.Fatal("unexpected certificate result", err)
	}
	if err := send(ctx, "example.com"); err != nil {
		t.Fatal(err)
	}
	if requests.Load() != 2 || dials.Load() != 2 {
		t.Fatalf("got %d requests, %d dials", requests.Load(), dials.Load())
	}
}

func pushService(t *testing.T, handle http.HandlerFunc) (func(context.Context, string) error, *atomic.Int32) {
	t.Helper()
	s, err := New(privateKey, "mailto:ops@example.org")
	if err != nil {
		t.Fatal(err)
	}
	server := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if n, err := io.Copy(io.Discard, r.Body); err != nil || n < 103 {
			t.Errorf("incomplete push: %d bytes, %v", n, err)
			return
		}
		handle(w, r)
	}))
	t.Cleanup(server.Close)
	ip := netip.MustParseAddr("192.0.2.1")
	var dials atomic.Int32
	s.connections.dial = func(ctx context.Context, network, address string) (net.Conn, error) {
		dials.Add(1)
		return (&net.Dialer{}).DialContext(ctx, network, server.Listener.Addr().String())
	}
	roots := x509.NewCertPool()
	roots.AddCert(server.Certificate())
	tr := s.connections.transport(ip)
	tr.TLSClientConfig = &tls.Config{RootCAs: roots}
	t.Cleanup(tr.CloseIdleConnections)
	return func(ctx context.Context, host string) error {
		req, err := s.Request(ctx, "https://"+host+"/push", browserKey, authKey, []byte("hello"))
		if err != nil {
			return err
		}
		return s.Send(req, ip)
	}, &dials
}

func TestPushCancellation(t *testing.T) {
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	send, _ := pushService(t, func(w http.ResponseWriter, r *http.Request) {
		cancel()
		<-r.Context().Done()
	})
	if err := send(ctx, "example.com"); !errors.Is(err, context.Canceled) {
		t.Fatal(err)
	}
}
