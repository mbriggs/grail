// Package forwarded shares verified proxy metadata between HTTP handlers.
package forwarded

import (
	"context"
	"net/http"
	"net/netip"
)

type key struct{}
type info struct {
	ip    netip.Addr
	https bool
}

// With records the result of web.TrustProxies without changing r.TLS.
func With(r *http.Request, ip netip.Addr, https bool) *http.Request {
	return r.WithContext(context.WithValue(r.Context(), key{}, info{ip, https}))
}

func IP(r *http.Request) netip.Addr {
	f, _ := r.Context().Value(key{}).(info)
	return f.ip
}

// Network is what to count a client by: its IPv4 address, or the /64 of its IPv6
// address, which usually has one owner. It is empty without an address, as for a peer on
// a socket.
func Network(r *http.Request) string {
	ip := IP(r)
	if !ip.IsValid() {
		ip = Peer(r)
	}
	ip = ip.Unmap()
	switch {
	case !ip.IsValid():
		return ""
	case ip.Is4():
		return ip.String()
	}
	return netip.PrefixFrom(ip, 64).Masked().String()
}

// Peer is the address that a request came from directly, which can be a proxy's.
func Peer(r *http.Request) netip.Addr {
	if addr, err := netip.ParseAddrPort(r.RemoteAddr); err == nil {
		return addr.Addr().Unmap()
	}
	addr, _ := netip.ParseAddr(r.RemoteAddr)
	return addr.Unmap()
}

func IsHTTPS(r *http.Request) bool {
	if f, ok := r.Context().Value(key{}).(info); ok {
		return f.https
	}
	return r.TLS != nil
}
