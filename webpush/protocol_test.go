package webpush

import (
	"context"
	"crypto/tls"
	"crypto/x509"
	"net"
	"net/http"
	"net/http/httptest"
	"net/netip"
	"strconv"
	"sync/atomic"
	"testing"
	"time"
)

func TestDeliveryProtocols(t *testing.T) {
	for _, proto := range []int{1, 2} {
		t.Run(strconv.Itoa(proto), func(t *testing.T) {
			ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
			var dials, requests atomic.Int32
			server := httptest.NewUnstartedServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if r.ProtoMajor != proto {
					t.Errorf("got %s, want HTTP/%d", r.Proto, proto)
				}
				n := requests.Add(1)
				if n == 4 {
					// The service accepted the notification but stalled before
					// finishing its reply. A retry would deliver a duplicate.
					w.Header().Set("Content-Length", "1")
					w.WriteHeader(http.StatusCreated)
					if err := http.NewResponseController(w).Flush(); err != nil {
						t.Error(err)
					}
				}
				if n == 3 || n == 4 {
					select {
					case <-ctx.Done():
					case <-r.Context().Done():
					}
					return
				}
				w.WriteHeader(http.StatusCreated)
			}))
			server.EnableHTTP2 = proto == 2
			server.StartTLS()
			defer server.Close()
			defer cancel()
			sender, err := New(privateKey, "mailto:ops@example.org")
			if err != nil {
				t.Fatal(err)
			}
			defer sender.CloseIdleConnections()
			sender.connections.dial = func(ctx context.Context, network, _ string) (net.Conn, error) {
				dials.Add(1)
				return (&net.Dialer{}).DialContext(ctx, network, server.Listener.Addr().String())
			}
			ip := netip.MustParseAddr("8.8.8.8")
			transport := sender.connections.transport(ip)
			if transport.ResponseHeaderTimeout > 0 {
				transport.ResponseHeaderTimeout = 250 * time.Millisecond
			}
			roots := x509.NewCertPool()
			roots.AddCert(server.Certificate())
			transport.TLSClientConfig = &tls.Config{RootCAs: roots, MinVersion: tls.VersionTLS12}
			send := func() error {
				return sender.Send(ctx, testProviders("example.com", ip), Notification{Endpoint: "https://example.com/send", P256dh: browserKey, Auth: authKey, Payload: []byte("ready")})
			}
			for range 2 {
				if sendErr := send(); sendErr != nil {
					t.Fatal(sendErr)
				}
			}
			if dials.Load() != 1 {
				t.Errorf("expected one connection for two requests, got %d", dials.Load())
			}
			if transport.ResponseHeaderTimeout <= 0 {
				t.Fatal("delivery can wait indefinitely for headers")
			}
			if sendErr := send(); sendErr == nil || ctx.Err() != nil || requests.Load() != 3 {
				t.Fatalf("stalled response: %v, outer deadline: %v", sendErr, ctx.Err())
			}
			if sendErr := send(); sendErr != nil || ctx.Err() != nil || requests.Load() != 4 {
				t.Fatalf("accepted delivery stalled or retried: %v, outer deadline: %v, requests: %d", sendErr, ctx.Err(), requests.Load())
			}
			if sendErr := send(); sendErr != nil || requests.Load() != 5 {
				t.Fatalf("transport did not recover: %v, requests: %d", sendErr, requests.Load())
			}
		})
	}
}
