package publichttp

import (
	"context"
	"net"
	"net/http"
	"net/netip"
	"sync"
	"time"

	"github.com/mbriggs/grail/internal/errtree"
)

func validRequest(r *http.Request) bool {
	u := r.URL
	return u != nil && (u.Scheme == "http" || u.Scheme == "https") && u.Hostname() != "" &&
		u.User == nil && u.Opaque == "" && (r.Host == "" || r.Host == u.Host)
}

// RoundTrip checks each request, including redirects followed by http.Client.
// It bypasses environment proxies and keeps the original host for TLS and HTTP.
// Give the request a deadline covering DNS, redirects and reading the body.
func (t Transport) RoundTrip(r *http.Request) (*http.Response, error) {
	return t.roundTrip(r, (&net.Dialer{Timeout: t.timeout()}).DialContext)
}

// A rejected request never reaches net/http's transport, which normally
// owns closing the body. Keep both the rejection and any close failure.
func reject(r *http.Request, cause error) (*http.Response, error) {
	if r.Body != nil {
		errtree.Append(&cause, r.Body.Close())
	}
	return nil, cause
}

func (t Transport) roundTrip(r *http.Request, dial func(context.Context, string, string) (net.Conn, error)) (*http.Response, error) {
	if !validRequest(r) {
		return reject(r, errDestination)
	}
	ip, err := t.Resolve(r.Context(), r.URL.Hostname())
	if err != nil {
		return reject(r, err)
	}
	tr := t.pinned(ip, dial)
	// A dial may outlive the request context in net/http. This transport
	// has only one caller, so cancel any outstanding handshake on return.
	defer tr.CloseIdleConnections()
	return tr.RoundTrip(r)
}

// A fresh transport prevents retries on stale connections and reuse of a
// connection to an address selected by a previous DNS answer.
func (t Transport) pinned(ip netip.Addr, dial func(context.Context, string, string) (net.Conn, error)) *http.Transport {
	return &http.Transport{
		DisableKeepAlives: true,
		// A custom dialer otherwise disables HTTP/2 negotiation.
		ForceAttemptHTTP2: true,
		// A body has a limit in Options, but headers would have net/http's megabyte.
		MaxResponseHeaderBytes: 64 << 10,
		TLSHandshakeTimeout:    t.timeout(),
		DialContext: func(ctx context.Context, network, address string) (net.Conn, error) {
			_, port, err := net.SplitHostPort(address)
			if err != nil {
				return nil, err
			}
			conn, err := dial(ctx, network, net.JoinHostPort(ip.String(), port))
			if err != nil {
				return nil, err
			}
			return &timedConn{Conn: conn, timeout: t.timeout()}, nil
		},
	}
}

func (t Transport) timeout() time.Duration {
	if t.Timeout > 0 {
		return t.Timeout
	}
	return 7 * time.Second
}

type timedConn struct {
	readDeadline, writeDeadline time.Time
	net.Conn
	timeout time.Duration
	mu      sync.Mutex
}

func (c *timedConn) SetDeadline(t time.Time) error {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.readDeadline, c.writeDeadline = t, t
	return c.Conn.SetDeadline(t)
}
func (c *timedConn) SetReadDeadline(t time.Time) error {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.readDeadline = t
	return c.Conn.SetReadDeadline(t)
}
func (c *timedConn) SetWriteDeadline(t time.Time) error {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.writeDeadline = t
	return c.Conn.SetWriteDeadline(t)
}
func (c *timedConn) deadline(explicit time.Time) time.Time {
	idle := time.Now().Add(c.timeout)
	if !explicit.IsZero() && explicit.Before(idle) {
		return explicit
	}
	return idle
}
func (c *timedConn) Read(p []byte) (int, error) {
	c.mu.Lock()
	err := c.Conn.SetReadDeadline(c.deadline(c.readDeadline))
	c.mu.Unlock()
	if err != nil {
		return 0, err
	}
	return c.Conn.Read(p)
}
func (c *timedConn) Write(p []byte) (int, error) {
	c.mu.Lock()
	err := c.Conn.SetWriteDeadline(c.deadline(c.writeDeadline))
	c.mu.Unlock()
	if err != nil {
		return 0, err
	}
	return c.Conn.Write(p)
}
