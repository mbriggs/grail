package web

import (
	"fmt"
	"net/http"
	"net/netip"
	"strings"

	"github.com/mbriggs/grail/internal/forwarded"
)

func peer(r *http.Request) netip.Addr { return forwarded.Peer(r) }

// RemoteIP returns the client IP after explicitly configured proxy processing.
// Direct requests never interpret forwarding headers.
func RemoteIP(r *http.Request) string {
	if ip := forwarded.IP(r); ip.IsValid() {
		return ip.String()
	}
	if ip := peer(r); ip.IsValid() {
		return ip.String()
	}
	return r.RemoteAddr
}

// RemoteNetwork is what to count a visitor by. It is RemoteIP for IPv4. An IPv6 address
// gives its /64 network, since one visitor usually has all of that and could change
// address for every try. It is empty for a request without an address, such as one from
// a proxy on a socket.
func RemoteNetwork(r *http.Request) string { return forwarded.Network(r) }

// IsHTTPS reports the browser-facing scheme without modifying r.TLS.
func IsHTTPS(r *http.Request) bool {
	return forwarded.IsHTTPS(r)
}

// TrustProxies accepts a comma-separated list of proxy CIDRs. The last proxy
// must overwrite X-Forwarded-Proto and append the connecting address to
// X-Forwarded-For. Empty configuration trusts no proxies.
func TrustProxies(next http.Handler, cidrs string) (http.Handler, error) {
	if strings.TrimSpace(cidrs) == "" {
		return next, nil
	}
	trusted, err := trustedPrefixes(cidrs)
	if err != nil {
		return nil, err
	}
	return trustProxies(next, trusted), nil
}

func trustedPrefixes(cidrs string) ([]netip.Prefix, error) {
	var trusted []netip.Prefix
	for _, raw := range strings.Split(cidrs, ",") {
		p, err := netip.ParsePrefix(strings.TrimSpace(raw))
		if err != nil || p.Addr().Is4In6() {
			return nil, fmt.Errorf("invalid trusted proxy prefix %q", raw)
		}
		trusted = append(trusted, p.Masked())
	}
	return trusted, nil
}
func trustProxies(next http.Handler, trusted []netip.Prefix) http.Handler {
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
		next.ServeHTTP(w, forwarded.With(r, ip, proto[0] == "https"))
	})
}

// hostCookieName scopes HTTPS cookies to the issuing host. Set Path=/,
// Secure and no Domain on these cookies.
func hostCookieName(r *http.Request, name string) string {
	if IsHTTPS(r) {
		return "__Host-" + name
	}
	return name
}
