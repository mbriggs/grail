package web

import (
	"net"
	"net/http"
	"net/netip"
	"strconv"
	"strings"
)

// HostAuthorization admits only the configured host names. A host without a
// port allows any valid port. A listed port requires an exact match.
// Subdomains must be listed explicitly. Forwarded headers are not consulted.
func HostAuthorization(hosts ...string) func(http.Handler) http.Handler {
	allowed := make(map[string]bool, len(hosts))
	for _, host := range hosts {
		if validAuthority(host) {
			allowed[strings.ToLower(host)] = true
		}
	}
	return func(next http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if !allowedAuthority(r.Host, allowed) {
				http.Error(w, "Forbidden host.", http.StatusForbidden)
				return
			}
			next.ServeHTTP(w, r)
		})
	}
}

func allowedAuthority(host string, allowed map[string]bool) bool {
	if !validAuthority(host) {
		return false
	}
	host = strings.ToLower(host)
	if allowed[host] {
		return true
	}
	name, _, err := net.SplitHostPort(host)
	if err != nil {
		return false
	}
	if strings.Contains(name, ":") {
		name = "[" + name + "]"
	}
	return allowed[name]
}

func validAuthority(host string) bool {
	if strings.HasPrefix(host, "[") {
		if strings.HasSuffix(host, "]") {
			addr, err := netip.ParseAddr(host[1 : len(host)-1])
			return err == nil && addr.Is6() && addr.Zone() == ""
		}
		pair, err := netip.ParseAddrPort(host)
		return err == nil && pair.Addr().Is6() && pair.Addr().Zone() == "" && pair.Port() != 0
	}
	if !scriptHost.MatchString(host) {
		return false
	}
	_, port, hasPort := strings.Cut(host, ":")
	if !hasPort {
		return true
	}
	n, err := strconv.ParseUint(port, 10, 16)
	return err == nil && n > 0
}
