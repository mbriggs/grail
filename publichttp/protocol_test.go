package publichttp

import (
	"context"
	"crypto/tls"
	"crypto/x509"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"net/netip"
	"sync/atomic"
	"testing"
	"time"

	"github.com/mbriggs/grail/internal/testcases"
)

func TestPinnedProtocols(t *testing.T) {
	for _, protocol := range []int{1, 2} {
		t.Run(fmt.Sprintf("HTTP%d", protocol), func(t *testing.T) {
			interrupted := make(chan struct{})
			server := httptest.NewUnstartedServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if r.Host != "example.com" || r.TLS.ServerName != "example.com" {
					t.Errorf("lost HTTP or TLS hostname: %s %s", r.Host, r.TLS.ServerName)
				}
				if r.URL.Path == "/stream" {
					defer close(interrupted)
					// A canceled stream cannot terminate as a complete chunked response.
					w.Header().Set("Content-Length", "2")
					testcases.WriteString(t, w, "a")
					if err := http.NewResponseController(w).Flush(); err != nil {
						t.Error(err)
					}
					<-r.Context().Done()
					return
				}
				w.Header().Set("Content-Length", "5")
				testcases.WriteString(t, w, "grail")
			}))
			server.EnableHTTP2 = protocol == 2
			server.StartTLS()
			defer server.Close()
			defer server.CloseClientConnections()

			var dials atomic.Int32
			dial := func(ctx context.Context, network, address string) (net.Conn, error) {
				dials.Add(1)
				if address != "8.8.8.8:443" {
					return nil, fmt.Errorf("unexpected pinned address %q", address)
				}
				return new(net.Dialer).DialContext(ctx, network, server.Listener.Addr().String())
			}
			tr := Transport{Timeout: 5 * time.Second}.pinned(netip.MustParseAddr("8.8.8.8"), dial)
			defer tr.CloseIdleConnections()
			roots := x509.NewCertPool()
			roots.AddCert(server.Certificate())
			tr.TLSClientConfig = &tls.Config{MinVersion: tls.VersionTLS12, RootCAs: roots}
			client := Options{Transport: tr, MaxBytes: 3, Timeout: 5 * time.Second}.Client()

			// HEAD carries the resource length, even when GET would exceed the limit.
			res := fetchPinned(t, t.Context(), client, http.MethodHead, "/", protocol)
			body, err := io.ReadAll(res.Body)
			if err = errors.Join(err, res.Body.Close()); err != nil || len(body) != 0 || res.ContentLength != 5 {
				t.Fatalf("HEAD body=%q length=%d: %v", body, res.ContentLength, err)
			}
			req, err := http.NewRequestWithContext(t.Context(), http.MethodGet, "https://example.com/", nil)
			if err != nil {
				t.Fatal(err)
			}
			tooLarge, err := client.Do(req)
			if tooLarge != nil {
				err = errors.Join(err, tooLarge.Body.Close())
			}
			if max, ok := errors.AsType[*http.MaxBytesError](err); !ok || max.Limit != 3 || tooLarge != nil {
				t.Fatalf("oversized response: %v", err)
			}
			// The transport must retire the connection even if invoked directly
			// a second time, as a fresh DNS answer may select a different IP.
			if n := dials.Load(); n != 2 {
				t.Fatalf("expected two independent TLS dials, got %d", n)
			}

			ctx, cancel := context.WithCancel(t.Context())
			defer cancel()
			res = fetchPinned(t, ctx, client, http.MethodGet, "/stream", protocol)
			var prefix [1]byte
			_, err = io.ReadFull(res.Body, prefix[:])
			cancel()
			_, readErr := io.ReadAll(res.Body)
			closeErr := res.Body.Close()
			if err != nil || prefix[0] != 'a' || !errors.Is(readErr, context.Canceled) || closeErr != nil {
				t.Fatalf("canceled body after %q: %v, %v, %v", prefix, err, readErr, closeErr)
			}
			select {
			case <-interrupted:
			case <-time.After(3 * time.Second):
				t.Fatal("server still writing after read cancellation")
			}
		})
	}
}

func fetchPinned(t *testing.T, ctx context.Context, client *http.Client, method, path string, protocol int) *http.Response {
	t.Helper()
	req, err := http.NewRequestWithContext(ctx, method, "https://example.com"+path, nil)
	if err != nil {
		t.Fatal(err)
	}
	res, err := client.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	if res.ProtoMajor != protocol || res.StatusCode != http.StatusOK || res.TLS == nil {
		t.Fatalf("pinned request got %s %s, want HTTPS over HTTP/%d: %v", res.Proto, res.Status, protocol, res.Body.Close())
	}
	return res
}
