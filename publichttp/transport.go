package publichttp

import (
	"context"
	"net"
	"net/http"
	"sync"
	"time"
)

// NewClient checks each destination and limits the whole request, including
// redirects and body reads. A nonpositive timeout uses seven seconds.
func NewClient(timeout time.Duration) *http.Client {
	tr := Transport{Timeout: timeout}
	return &http.Client{Transport: tr, Timeout: tr.timeout()}
}

// RoundTrip checks each request, including redirects followed by http.Client.
// It bypasses environment proxies and keeps the original host for TLS and HTTP.
// Give the request a deadline covering DNS, redirects and reading the body.
func (t Transport) RoundTrip(r *http.Request) (*http.Response, error) {
	return t.roundTrip(r, (&net.Dialer{Timeout: t.timeout()}).DialContext)
}

func (t Transport) roundTrip(r *http.Request, dial func(context.Context, string, string) (net.Conn, error)) (*http.Response, error) {
	u := r.URL
	if u == nil || (u.Scheme != "http" && u.Scheme != "https") || u.User != nil || u.Opaque != "" || (r.Host != "" && r.Host != u.Host) {
		if r.Body != nil {
			r.Body.Close()
		}
		return nil, errDestination
	}
	ip, err := t.Resolve(r.Context(), u.Hostname())
	if err != nil {
		if r.Body != nil {
			r.Body.Close()
		}
		return nil, err
	}
	// A fresh transport prevents retries on stale connections and reuse of a
	// connection to an address selected by a previous DNS answer.
	tr := http.Transport{
		DisableKeepAlives:   true,
		TLSHandshakeTimeout: t.timeout(),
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
	return tr.RoundTrip(r)
}

func (t Transport) timeout() time.Duration {
	if t.Timeout > 0 {
		return t.Timeout
	}
	return 7 * time.Second
}

type timedConn struct {
	net.Conn
	timeout                     time.Duration
	mu                          sync.Mutex
	readDeadline, writeDeadline time.Time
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
