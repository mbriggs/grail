package web

import (
	"context"
	"fmt"
	"net/http"
	"net/netip"
	"strings"
)

type forwarding struct {
	ip    netip.Addr
	https bool
}
type forwardingKey struct{}

func peer(r *http.Request) netip.Addr {
	if addr, err := netip.ParseAddrPort(r.RemoteAddr); err == nil {
		return addr.Addr().Unmap()
	}
	addr, _ := netip.ParseAddr(r.RemoteAddr)
	return addr.Unmap()
}

// RemoteIP returns the client IP after explicitly configured proxy processing.
// Direct requests never interpret forwarding headers.
func RemoteIP(r *http.Request) string {
	if f, ok := r.Context().Value(forwardingKey{}).(forwarding); ok {
		return f.ip.String()
	}
	if ip := peer(r); ip.IsValid() {
		return ip.String()
	}
	return r.RemoteAddr
}

// IsHTTPS reports the browser-facing scheme without modifying r.TLS.
func IsHTTPS(r *http.Request) bool {
	if f, ok := r.Context().Value(forwardingKey{}).(forwarding); ok {
		return f.https
	}
	return r.TLS != nil
}

// TrustProxies accepts a comma-separated list of proxy CIDRs. The last proxy
// must overwrite X-Forwarded-Proto and append the connecting address to
// X-Forwarded-For. Empty configuration trusts no proxies.
func TrustProxies(next http.Handler, cidrs string) (http.Handler, error) {
	if strings.TrimSpace(cidrs) == "" {
		return next, nil
	}
	var trusted []netip.Prefix
	for _, raw := range strings.Split(cidrs, ",") {
		p, err := netip.ParsePrefix(strings.TrimSpace(raw))
		if err != nil || p.Addr().Is4In6() {
			return nil, fmt.Errorf("invalid trusted proxy prefix %q", raw)
		}
		trusted = append(trusted, p.Masked())
	}
	contains := func(ip netip.Addr) bool {
		for _, p := range trusted {
			if p.Contains(ip) {
				return true
			}
		}
		return false
	}
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		ip := peer(r)
		if !contains(ip) {
			next.ServeHTTP(w, r)
			return
		}
		proto := r.Header.Values("X-Forwarded-Proto")
		if len(proto) != 1 || (proto[0] != "https" && proto[0] != "http") {
			http.Error(w, "Invalid forwarded protocol.", http.StatusBadRequest)
			return
		}
		chain := strings.Split(strings.Join(r.Header.Values("X-Forwarded-For"), ","), ",")
		for i := len(chain) - 1; i >= 0 && contains(ip); i-- {
			addr, err := netip.ParseAddr(strings.TrimSpace(chain[i]))
			if err != nil || addr.Zone() != "" {
				http.Error(w, "Invalid forwarded address.", http.StatusBadRequest)
				return
			}
			ip = addr.Unmap()
		}
		info := forwarding{ip, proto[0] == "https"}
		next.ServeHTTP(w, r.WithContext(context.WithValue(r.Context(), forwardingKey{}, info)))
	}), nil
}

// HostCookieName scopes HTTPS cookies to the issuing host. Set Path=/,
// Secure and no Domain on these cookies.
func HostCookieName(r *http.Request, name string) string {
	if IsHTTPS(r) {
		return "__Host-" + name
	}
	return name
}
