package webpush

import (
	"context"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/tls"
	"crypto/x509"
	"math/big"
	"net"
	"net/http"
	"net/http/httptest"
	"net/netip"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

func TestPushPoolBound(t *testing.T) {
	var pools connections
	for n := 1; n <= 40; n++ {
		tr := pools.transport(netip.AddrFrom4([4]byte{192, 0, 2, byte(n)}))
		if len(pools.pools) != min(n, 15) || tr.MaxIdleConns != 10 || tr.MaxIdleConnsPerHost != 10 || tr.IdleConnTimeout != 30*time.Second || tr.Proxy != nil {
			t.Fatalf("unexpected pool limits at %d addresses", n)
		}
	}
}

type observedConn struct {
	net.Conn
	notify func()
}

func (c observedConn) Close() error {
	err := c.Conn.Close()
	c.notify()
	return err
}

func TestPushReconnect(t *testing.T) {
	sender, err := New(privateKey, "mailto:ops@example.org")
	if err != nil {
		t.Fatal(err)
	}
	defer sender.CloseIdleConnections()
	var requests, dials atomic.Int32
	service := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		requests.Add(1)
		w.WriteHeader(201)
	}))
	defer service.Close()
	other := httptest.NewUnstartedServer(service.Config.Handler)
	roots := x509.NewCertPool()
	roots.AddCert(service.Certificate())
	wrong := pushCertificate(t, "other.example")
	other.TLS = &tls.Config{Certificates: []tls.Certificate{wrong}}
	other.StartTLS()
	defer other.Close()
	roots.AddCert(other.Certificate())
	ip := netip.MustParseAddr("8.8.8.8")
	sender.connections.transport(ip).TLSClientConfig = &tls.Config{RootCAs: roots}
	closed := make(chan struct{}, 2)
	sender.connections.dial = func(ctx context.Context, network, address string) (net.Conn, error) {
		if address != "8.8.8.8:443" {
			t.Errorf("unexpected destination %s", address)
		}
		target := service
		if dials.Add(1) == 2 {
			target = other
		}
		conn, err := (&net.Dialer{}).DialContext(ctx, network, target.Listener.Addr().String())
		if err != nil || target == other {
			return conn, err
		}
		return observedConn{conn, sync.OnceFunc(func() {
			select {
			case closed <- struct{}{}:
			default:
			}
		})}, nil
	}
	send := func(addr netip.Addr) error {
		return sender.Send(t.Context(), testProviders("example.com", addr), Notification{
			Endpoint: "https://example.com/secret", P256dh: browserKey, Auth: authKey, Payload: []byte("hello"),
		})
	}
	if send(netip.Addr{}) == nil || dials.Load() != 0 {
		t.Fatal("unpinned push")
	}
	if err := send(ip); err != nil {
		t.Fatal(err)
	}
	disconnect := func() {
		t.Helper()
		service.CloseClientConnections()
		select {
		case <-closed:
		case <-time.After(5 * time.Second):
			t.Fatal("client missed idle disconnect")
		}
	}
	disconnect()
	if err := send(ip); err == nil || dials.Load() != 2 || requests.Load() != 1 {
		t.Fatalf("wrong certificate: %v, %d dials, %d requests", err, dials.Load(), requests.Load())
	}
	if err := send(ip); err != nil {
		t.Fatal(err)
	}
	disconnect()
	if err := send(ip); err != nil || dials.Load() != 4 || requests.Load() != 3 {
		t.Fatalf("reconnect: %v, %d dials, %d requests", err, dials.Load(), requests.Load())
	}
	sender.CloseIdleConnections()
	if err := send(ip); err != nil || dials.Load() != 5 || requests.Load() != 4 {
		t.Fatalf("shutdown: %v, %d dials, %d requests", err, dials.Load(), requests.Load())
	}
}

// silentConn stops delivering in both directions without closing, as when a router
// forgets the connection.
type silentConn struct {
	net.Conn
	silent *atomic.Bool
}

func (c silentConn) Write(p []byte) (int, error) {
	if c.silent.Load() {
		return len(p), nil
	}
	return c.Conn.Write(p)
}

func TestSilentConnection(t *testing.T) {
	sender, err := New(privateKey, "mailto:ops@example.org")
	if err != nil {
		t.Fatal(err)
	}
	defer sender.CloseIdleConnections()
	service := httptest.NewUnstartedServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.ProtoMajor != 2 {
			t.Error(r.Proto)
		}
		w.WriteHeader(201)
	}))
	service.EnableHTTP2 = true
	service.StartTLS()
	defer service.Close()
	roots := x509.NewCertPool()
	roots.AddCert(service.Certificate())
	ip := netip.MustParseAddr("8.8.8.8")
	sender.connections.quiet = 100 * time.Millisecond
	sender.connections.transport(ip).TLSClientConfig = &tls.Config{RootCAs: roots}
	var silent []*atomic.Bool
	sender.connections.dial = func(ctx context.Context, network, _ string) (net.Conn, error) {
		conn, err := (&net.Dialer{}).DialContext(ctx, network, service.Listener.Addr().String())
		silent = append(silent, new(atomic.Bool))
		return silentConn{conn, silent[len(silent)-1]}, err
	}
	send := func() error {
		ctx, cancel := context.WithTimeout(t.Context(), 2*time.Second)
		defer cancel()
		return sender.Send(ctx, testProviders("example.com", ip), Notification{
			Endpoint: "https://example.com/secret", P256dh: browserKey, Auth: authKey, Payload: []byte("hello"),
		})
	}
	if err := send(); err != nil {
		t.Fatal(err)
	}
	silent[0].Store(true)
	first := send() // It may already be on its way when the silence is noticed.
	if err := send(); err != nil || len(silent) != 2 {
		t.Errorf("after the connection went silent: %v, then %v, %d connections", first, err, len(silent))
	}
}

func pushCertificate(t *testing.T, host string) tls.Certificate {
	t.Helper()
	key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	leaf := &x509.Certificate{SerialNumber: big.NewInt(1), DNSNames: []string{host}, NotBefore: time.Now().Add(-time.Hour), NotAfter: time.Now().Add(time.Hour)}
	der, err := x509.CreateCertificate(rand.Reader, leaf, leaf, &key.PublicKey, key)
	if err != nil {
		t.Fatal(err)
	}
	return tls.Certificate{Certificate: [][]byte{der}, PrivateKey: key}
}
