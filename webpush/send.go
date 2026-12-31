package webpush

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/netip"
	"sync"
	"time"
)

// ErrExpired means the provider returned HTTP 404 or 410 for this subscription.
var ErrExpired = errors.New("webpush: subscription expired")

// StatusError is a provider's non-success HTTP status other than 404 or 410.
// The response body and subscription URL are deliberately omitted.
type StatusError int

func (status StatusError) Error() string {
	return fmt.Sprintf("push service returned HTTP %d", int(status))
}

// CloseIdleConnections drops the sender's idle TLS connections. In-flight
// requests may finish and later sends can establish fresh connections.
func (s *Sender) CloseIdleConnections() {
	p := &s.connections
	p.mu.Lock()
	defer p.mu.Unlock()
	for _, tr := range p.pools {
		tr.CloseIdleConnections()
	}
}

type connections struct {
	pools map[netip.Addr]*http.Transport
	dial  func(context.Context, string, string) (net.Conn, error)
	mu    sync.Mutex
	quiet time.Duration // How long an HTTP/2 connection is trusted without a sign of life.
}

// Each transport pins one approved address. net/http keys its own idle
// connections by the original host, preserving SNI and certificate checks.
func (p *connections) transport(ip netip.Addr) *http.Transport {
	p.mu.Lock()
	defer p.mu.Unlock()
	if existing := p.pools[ip]; existing != nil {
		return existing
	}
	if p.pools == nil {
		p.pools = make(map[netip.Addr]*http.Transport)
	}
	// Keep a ten-way delivery burst warm on one provider without
	// increasing the 150 idle slots across retained address pools.
	const perAddress = 10
	if len(p.pools) >= 150/perAddress {
		for addr, pool := range p.pools {
			delete(p.pools, addr)
			pool.CloseIdleConnections()
			break
		}
	}
	// A provider or a router can drop a connection without a word. Notice before the
	// response timeout, or every notification for this address waits on it and is lost.
	quiet := cmp.Or(p.quiet, 5*time.Second)
	tr := &http.Transport{
		HTTP2: &http.HTTP2Config{SendPingTimeout: quiet, PingTimeout: quiet / 2},
		DialContext: func(ctx context.Context, network, address string) (net.Conn, error) {
			_, port, err := net.SplitHostPort(address)
			if err != nil {
				return nil, err
			}
			return p.dial(ctx, network, net.JoinHostPort(ip.String(), port))
		},
		ForceAttemptHTTP2: true, ResponseHeaderTimeout: 10 * time.Second,
		MaxIdleConns: perAddress, MaxIdleConnsPerHost: perAddress,
		IdleConnTimeout: 30 * time.Second, TLSHandshakeTimeout: 5 * time.Second,
	}
	p.pools[ip] = tr
	return tr
}

// Notification supplies a browser subscription and the plaintext for one
// delivery. Urgency and TTL (seconds) default to the service's urgency and
// four weeks. Set TTL to "0" to require immediate delivery.
type Notification struct {
	Endpoint, P256dh, Auth string
	Urgency, TTL           string
	Payload                []byte
}

// Send checks the current provider address before preparing the request,
// even when reusing a connection. The default transport allows ten seconds
// for response headers and one second to drain a small response for reuse.
// Set a deadline on ctx to bound the entire delivery.
func (s *Sender) Send(ctx context.Context, providers Providers, n Notification) error {
	ip, err := providers.Resolve(ctx, n.Endpoint)
	if err != nil {
		return err
	}
	req, err := s.request(ctx, n.Endpoint, n.P256dh, n.Auth, n.Payload)
	if err != nil {
		return err
	}
	if n.Urgency != "" {
		req.Header.Set("Urgency", n.Urgency)
	}
	if n.TTL != "" {
		req.Header.Set("TTL", n.TTL)
	}
	if providers.Transport != nil {
		return providers.Transport(req, ip)
	}
	// RoundTrip never follows redirects. Neither errors nor responses may
	// expose the capability URL or provider response body in diagnostics.
	delivery, cancel := context.WithCancel(ctx)
	defer cancel()
	transport := s.connections.transport(ip)
	res, err := transport.RoundTrip(req.WithContext(delivery))
	if err != nil {
		if cause := ctx.Err(); cause != nil {
			// net/http detaches connection setup from the request. Stop
			// abandoned handshakes in this provider's pool. Established
			// connections serving other requests stay active.
			transport.CloseIdleConnections()
			return cause
		}
		return errors.New("push service unavailable")
	}
	// The final status determines delivery. A failed drain or close must
	// never turn a successful send into a retry of the same notification.
	if res.ContentLength != 0 && res.ContentLength <= 4096 {
		stop := time.AfterFunc(time.Second, cancel)
		_, _ = io.Copy(io.Discard, io.LimitReader(res.Body, 4096))
		stop.Stop()
	}
	_ = res.Body.Close()
	return deliveryStatus(res)
}

func deliveryStatus(res *http.Response) error {
	if res.StatusCode == http.StatusGone || res.StatusCode == http.StatusNotFound {
		return ErrExpired
	}
	if res.StatusCode/100 != 2 {
		if retry := res.Header.Get("Retry-After"); retry != "" {
			return &RetryError{Status: StatusError(res.StatusCode), RetryAfter: retry}
		}
		return StatusError(res.StatusCode)
	}
	return nil
}

// RetryError preserves the provider retry guidance without retaining its response.
type RetryError struct {
	RetryAfter string
	Status     StatusError
}

func (e *RetryError) Error() string { return e.Status.Error() }
func (e *RetryError) Unwrap() error { return e.Status }
