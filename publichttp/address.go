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
	// Timeout bounds each lookup, dial, TLS handshake, read and write.
	// By default DNS uses the caller's deadline. Operations otherwise
	// default to seven seconds. Set an overall deadline on the request.
	Timeout     time.Duration
	LookupNetIP func(context.Context, string, string) ([]netip.Addr, error)
}

var errDestination = errors.New("publichttp: no public destination")

// Resolve selects a public address for a bare hostname, preferring IPv4
// on dual-stack hosts. Use the returned address directly for the dial.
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
	if _, bounded := ctx.Deadline(); t.Timeout > 0 || !bounded {
		var cancel context.CancelFunc
		ctx, cancel = context.WithTimeout(ctx, t.timeout())
		defer cancel()
	}
	ips, err := lookup(ctx, "ip", host)
	if err != nil {
		return netip.Addr{}, err
	}
	if err := ctx.Err(); err != nil {
		return netip.Addr{}, err
	}
	if len(ips) == 0 {
		return netip.Addr{}, &net.DNSError{Err: "no addresses", Name: host, IsNotFound: true}
	}
	// Match Surfguard's family preference without reordering the resolver's slice.
	var v6 netip.Addr
	for _, ip := range ips {
		if !public(ip) {
			continue
		}
		if ip.Is4() {
			return ip, nil
		}
		if !v6.IsValid() {
			v6 = ip
		}
	}
	if v6.IsValid() {
		return v6, nil
	}
	return netip.Addr{}, errDestination
}

// Restrict IPv6 to global unicast space and exclude special-purpose
// networks that netip.IsGlobalUnicast includes (see Once's Surfguard).
func public(ip netip.Addr) bool {
	if ip.Zone() != "" {
		return false
	}
	// Only the well-known NAT64 prefix has a fixed IPv4 position. Check
	// the embedded address against the full IPv4 policy but dial the IPv6
	// address the resolver supplied. Refuse local-use translation prefixes.
	if netip.MustParsePrefix("64:ff9b::/96").Contains(ip) {
		raw := ip.As16()
		ip = netip.AddrFrom4([4]byte(raw[12:]))
	}
	if !ip.IsGlobalUnicast() || ip.IsPrivate() || (ip.Is6() && !netip.MustParsePrefix("2000::/3").Contains(ip)) {
		return false
	}
	for _, cidr := range []string{"0.0.0.0/8", "100.64.0.0/10", "168.63.129.16/32", "192.0.0.0/24", "192.0.2.0/24", "192.88.99.0/24", "198.18.0.0/15", "198.51.100.0/24", "203.0.113.0/24", "240.0.0.0/4", "2001::/23", "2001:db8::/32", "2002::/16", "3fff::/20"} {
		if netip.MustParsePrefix(cidr).Contains(ip) {
			return false
		}
	}
	return true
}
