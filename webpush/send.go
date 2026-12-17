package webpush

import (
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

// ErrExpired means the provider returned HTTP 410 for this subscription.
var ErrExpired = errors.New("webpush: subscription expired")

// StatusError is a provider's non-success HTTP status other than 410.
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
	mu    sync.Mutex
	pools map[netip.Addr]*http.Transport
	dial  func(context.Context, string, string) (net.Conn, error)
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
	tr := &http.Transport{
		DialContext: func(ctx context.Context, network, address string) (net.Conn, error) {
			_, port, err := net.SplitHostPort(address)
			if err != nil {
				return nil, err
			}
			return p.dial(ctx, network, net.JoinHostPort(ip.String(), port))
		},
		MaxIdleConns: perAddress, MaxIdleConnsPerHost: perAddress,
		IdleConnTimeout: 30 * time.Second, TLSHandshakeTimeout: 5 * time.Second,
	}
	p.pools[ip] = tr
	return tr
}

// Send delivers a Request to an address just resolved and approved by
// the caller for this endpoint. TLS still authenticates the original host.
// Redirects and environment proxies are disabled. Set a context deadline
// on Request to bound the entire exchange.
func (s *Sender) Send(req *http.Request, ip netip.Addr) error {
	if s == nil || s.key == nil || req == nil || req.URL == nil || req.URL.Scheme != "https" || !ip.IsValid() {
		return errors.New("webpush: invalid destination")
	}
	// RoundTrip never follows redirects. Neither errors nor responses may
	// expose the capability URL or provider response body in diagnostics.
	res, err := s.connections.transport(ip).RoundTrip(req)
	if err != nil {
		if cause := req.Context().Err(); cause != nil {
			return cause
		}
		return errors.New("push service unavailable")
	}
	defer res.Body.Close()
	_, _ = io.Copy(io.Discard, io.LimitReader(res.Body, 4096))
	if res.StatusCode == http.StatusGone {
		return ErrExpired
	}
	if res.StatusCode/100 != 2 {
		return StatusError(res.StatusCode)
	}
	return nil
}
