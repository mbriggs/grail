package web

import (
	"fmt"
	"net/http"
)

const framePolicy = "frame-ancestors 'none'; "

// App assembles the browser request stack around an ordinary mux. Mount
// non-browser endpoints such as signed webhooks separately. An empty Hosts
// list leaves host restrictions to the deployment's front end. An explicit
// port restricts that entry to the given port. List subdomains explicitly.
type App struct {
	// NotFound and InternalServerError are trusted static HTML. Empty strings
	// keep the plain text defaults.
	NotFound, InternalServerError string
	// Uploads limits concurrent uploads inside browser form protection.
	Uploads        *UploadLimit
	Scripts        *ScriptPolicy
	TrustedProxies string
	Hosts          []string
	Forms          FormProtection
	// DisableCSP omits the app policy when the deployment supplies its own.
	DisableCSP bool
}

// Handler validates deployment settings at startup. Request IDs are assigned
// before rejection. Only accepted hosts reach proxy and form processing.
func (a App) Handler(mux http.Handler) (http.Handler, error) {
	return a.handler(mux, nil, nil)
}

func (a App) handler(mux http.Handler, api *http.ServeMux, groups []RouteGroup) (http.Handler, error) {
	if mux == nil {
		return nil, fmt.Errorf("web: missing app handler")
	}
	for _, host := range a.Hosts {
		if !validAuthority(host) {
			return nil, fmt.Errorf("web: invalid host %q", host)
		}
	}
	next, err := a.browserHandler(mux)
	if err != nil {
		return nil, err
	}
	if api != nil {
		next = routeAPI(api, groups, next)
	}
	next, err = TrustProxies(next, a.TrustedProxies)
	if err != nil {
		return nil, err
	}
	if len(a.Hosts) > 0 {
		next = hostAuthorization(a.Hosts...)(next)
	}
	return RequestIDs(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("X-Content-Type-Options", "nosniff")
		w.Header().Set("X-Frame-Options", "DENY")
		w.Header().Set("Referrer-Policy", "strict-origin-when-cross-origin")
		if !a.DisableCSP {
			w.Header().Set("Content-Security-Policy", framePolicy+"object-src 'none'; base-uri 'self'")
		}
		next.ServeHTTP(w, r)
	})), nil
}

// browserHandler assembles the layers that independently authenticated API
// endpoints must bypass. Host and proxy checks apply to both paths.
func (a App) browserHandler(mux http.Handler) (http.Handler, error) {
	if a.DisableCSP && a.Scripts != nil {
		return nil, fmt.Errorf("web: cannot configure scripts with CSP disabled")
	}
	if err := a.Forms.Check(); err != nil {
		return nil, err
	}
	if a.NotFound != "" || a.InternalServerError != "" {
		mux = errorPages{a.NotFound, a.InternalServerError}.handler(mux)
	}
	if a.Uploads != nil {
		mux = a.Uploads.Handler(mux)
	}
	next := ReportErrors(mux)
	if a.Scripts != nil {
		var err error
		next, err = a.Scripts.handler(next)
		if err != nil {
			return nil, err
		}
	}
	return a.Forms.Handler(next), nil
}
