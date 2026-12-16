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

func IsHTTPS(r *http.Request) bool {
	if f, ok := r.Context().Value(key{}).(info); ok {
		return f.https
	}
	return r.TLS != nil
}
