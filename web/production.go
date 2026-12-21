package web

import (
	"errors"
	"net/http"
	"strings"
)

// Production validates deployment settings before opening a database. Apply
// the returned middleware outside the app so forwarded HTTPS is resolved once.
func Production(getenv func(string) string) (func(http.Handler) http.Handler, error) {
	if getenv("GRAIL_ENV") != "production" {
		return nil, errors.New("set GRAIL_ENV=production")
	}
	if getenv("GRAIL_DEBUG_ERRORS") == "1" || getenv("GRAIL_RELOAD_VIEWS") == "1" {
		return nil, errors.New("disable GRAIL_DEBUG_ERRORS and GRAIL_RELOAD_VIEWS in production")
	}
	hosts := strings.Split(getenv("GRAIL_ALLOWED_HOSTS"), ",")
	for i, h := range hosts {
		hosts[i] = strings.TrimSpace(h)
		if !validAuthority(hosts[i]) {
			return nil, errors.New("set GRAIL_ALLOWED_HOSTS to comma-separated host names")
		}
	}
	trusted, err := trustedPrefixes(getenv("GRAIL_TRUSTED_PROXIES"))
	if err != nil {
		return nil, errors.New("set GRAIL_TRUSTED_PROXIES to explicit TLS proxy CIDRs")
	}
	for _, p := range trusted {
		if p.Bits() == 0 {
			return nil, errors.New("set GRAIL_TRUSTED_PROXIES to explicit TLS proxy CIDRs")
		}
	}
	authorize := HostAuthorization(hosts...)
	return func(next http.Handler) http.Handler {
		return authorize(trustProxies(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if !IsHTTPS(r) {
				http.Error(w, "HTTPS required.", http.StatusForbidden)
				return
			}
			w.Header().Set("Strict-Transport-Security", "max-age=31536000")
			next.ServeHTTP(w, r)
		}), trusted))
	}, nil
}
