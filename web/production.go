package web

import (
	"errors"
	"log/slog"
	"net/http"
	"strings"
	"sync"

	"github.com/mbriggs/grail/internal/deverror"
	"github.com/mbriggs/grail/internal/environment"
	"github.com/mbriggs/grail/internal/forwarded"
)

// CheckEnvironment refuses to start a server that isn't told where it runs. Call it
// before opening the database. GRAIL_ENV is development, test, staging or production.
// The last two need the settings that Production checks. App can't refuse an unset
// GRAIL_ENV itself, since a test or a standalone handler has none.
func CheckEnvironment(getenv func(string) string) error {
	env := getenv("GRAIL_ENV")
	if env == "" {
		return errors.New("set GRAIL_ENV to production or staging on a server, or to development on your own machine, as grail server does")
	}
	if err := environment.Check(env); err != nil {
		return err
	}
	if !environment.Protected(env) {
		return nil
	}
	_, err := Production(getenv)
	return err
}

// Production validates deployment settings before opening a database.
// App applies this policy automatically when Env reports production or staging.
// Use the returned middleware only for standalone HTTP handlers.
func Production(getenv func(string) string) (func(http.Handler) http.Handler, error) {
	if !environment.Protected(getenv("GRAIL_ENV")) {
		return nil, errors.New("set GRAIL_ENV=production, or staging")
	}
	for _, name := range []string{"GRAIL_DEBUG_ERRORS", "GRAIL_RELOAD_VIEWS"} {
		if v := getenv(name); v != "" && v != "0" {
			return nil, errors.New("unset " + name + " in production")
		}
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
	env := getenv("GRAIL_ENV")
	if err := environment.Check(env); err != nil {
		return nil, err
	}
	if environment.Protected(env) {
		protect, err := Production(getenv)
		if err != nil {
			return nil, err
		}
		return protect(next), nil
	}
	next, err := TrustProxies(warnForwarded(next), getenv("GRAIL_TRUSTED_PROXIES"))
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

// warnForwarded notices a server that runs behind a proxy without being told so. It
// can't refuse to serve, since a visitor can send these headers too.
func warnForwarded(next http.Handler) http.Handler {
	warn := sync.OnceFunc(func() {
		slog.Warn("a request came through a proxy that GRAIL_TRUSTED_PROXIES doesn't list, so HTTPS and visitors' addresses are unknown. On a server also set GRAIL_ENV=production")
	})
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if (r.Header.Get("X-Forwarded-For") != "" || r.Header.Get("X-Forwarded-Proto") != "") && !forwarded.IP(r).IsValid() {
			warn()
		}
		next.ServeHTTP(w, r)
	})
}
