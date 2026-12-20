package web

import (
	"net"
	"net/http"
	"strings"
)

// HostAuthorization admits only the configured host names. Ports are ignored;
// subdomains must be listed explicitly. Forwarded headers are not consulted.
func HostAuthorization(hosts ...string) func(http.Handler) http.Handler {
	allowed := make(map[string]bool, len(hosts))
	for _, host := range hosts {
		allowed[strings.ToLower(host)] = true
	}
	return func(next http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			host := r.Host
			if name, _, err := net.SplitHostPort(host); err == nil {
				host = name
			}
			if !allowed[strings.ToLower(host)] {
				http.Error(w, "Forbidden host.", http.StatusForbidden)
				return
			}
			next.ServeHTTP(w, r)
		})
	}
}
