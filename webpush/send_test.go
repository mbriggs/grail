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
	"sync/atomic"
	"testing"
)

func TestPinnedPush(t *testing.T) {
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
	if calls.Load() != 6 || dials.Load() != 2 {
		t.Fatal(calls.Load(), dials.Load())
	}
}
