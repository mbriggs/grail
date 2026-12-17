// Package publichttp resolves public destinations and pins HTTP requests to
// the checked address. Callers choose URL, redirect, time and body limits.
package publichttp

import (
	"context"
	"errors"
	"net"
	"net/netip"
	"time"
)

// Transport makes one direct connection per request. The zero value uses
// net.DefaultResolver. LookupNetIP can select another DNS resolver.
type Transport struct {
	// Timeout bounds each dial, TLS handshake, read and write. Defaults to
	// seven seconds. Set a separate overall deadline on the request.
	Timeout     time.Duration
	LookupNetIP func(context.Context, string, string) ([]netip.Addr, error)
}

var errDestination = errors.New("publichttp: no public destination")

// Resolve returns the first public address for a bare hostname. Use the
// address directly when a protocol needs its own connection pool.
func (t Transport) Resolve(ctx context.Context, host string) (netip.Addr, error) {
	if host == "" {
		return netip.Addr{}, errDestination
	}
	if ip, err := netip.ParseAddr(host); err == nil {
		if public(ip) {
			return ip, nil
		}
		return netip.Addr{}, errDestination
	}
	lookup := t.LookupNetIP
	if lookup == nil {
		lookup = net.DefaultResolver.LookupNetIP
	}
	ips, err := lookup(ctx, "ip", host)
	if err != nil {
		return netip.Addr{}, err
	}
	for _, ip := range ips {
		if public(ip) {
			return ip, nil
		}
	}
	return netip.Addr{}, errDestination
}

// Restrict IPv6 to global unicast space and exclude special-purpose
// networks that netip.IsGlobalUnicast includes (see Once's Surfguard).
func public(ip netip.Addr) bool {
	if !ip.IsGlobalUnicast() || ip.IsPrivate() || ip.Zone() != "" || (ip.Is6() && !netip.MustParsePrefix("2000::/3").Contains(ip)) {
		return false
	}
	for _, cidr := range []string{"0.0.0.0/8", "100.64.0.0/10", "168.63.129.16/32", "192.0.0.0/24", "192.0.2.0/24", "192.88.99.0/24", "198.18.0.0/15", "198.51.100.0/24", "203.0.113.0/24", "240.0.0.0/4", "2001::/23", "2001:db8::/32", "2002::/16", "3fff::/20"} {
		if netip.MustParsePrefix(cidr).Contains(ip) {
			return false
		}
	}
	return true
}
