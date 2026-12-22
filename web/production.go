package web

import (
	"errors"
	"net/http"
	"strings"

	"github.com/mbriggs/grail/internal/deverror"
)

// Production validates deployment settings before opening a database.
// App applies this policy automatically when Env reports production.
// Use the returned middleware only for standalone HTTP handlers.
func Production(getenv func(string) string) (func(http.Handler) http.Handler, error) {
	if getenv("GRAIL_ENV") != "production" {
		return nil, errors.New("set GRAIL_ENV=production")
	}
	if getenv("GRAIL_DEBUG_ERRORS") == "1" || getenv("GRAIL_RELOAD_VIEWS") == "1" {
		return nil, errors.New("disable GRAIL_DEBUG_ERRORS and GRAIL_RELOAD_VIEWS in production")
	}
	if getenv(deverror.Env) != "" {
		return nil, errors.New("unset GRAIL_DEV_ERRORS in production")
	}
	hosts, err := allowedHosts(getenv("GRAIL_ALLOWED_HOSTS"))
	if err != nil {
		return nil, err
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
	authorize := hostAuthorization(hosts...)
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

func allowedHosts(raw string) ([]string, error) {
	hosts := strings.Split(raw, ",")
	for i, h := range hosts {
		hosts[i] = strings.TrimSpace(h)
		if !validAuthority(hosts[i]) {
			return nil, errors.New("set GRAIL_ALLOWED_HOSTS to comma-separated host names")
		}
	}
	return hosts, nil
}

func deployment(next http.Handler, getenv func(string) string) (http.Handler, error) {
	if getenv("GRAIL_ENV") == "production" {
		protect, err := Production(getenv)
		if err != nil {
			return nil, err
		}
		return protect(next), nil
	}
	next, err := TrustProxies(next, getenv("GRAIL_TRUSTED_PROXIES"))
	if err != nil {
		return nil, err
	}
	if raw := getenv("GRAIL_ALLOWED_HOSTS"); raw != "" {
		hosts, err := allowedHosts(raw)
		if err != nil {
			return nil, err
		}
		next = hostAuthorization(hosts...)(next)
	}
	return next, nil
}
