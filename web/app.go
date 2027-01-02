package web

import (
	"context"
	"fmt"
	"net/http"

	"github.com/mbriggs/grail/internal/deverror"
)

const framePolicy = "frame-ancestors 'none'; "

// App assembles the request stack around a browser handler.
type App struct {
	// Env supplies deployment settings at startup. Use os.Getenv in main.
	// Nil trusts no proxies and leaves host restrictions to the front end.
	Env func(string) string
	// Public patterns take precedence over all browser and API routes.
	// API patterns match only if no browser pattern matches the original
	// request. Both muxes bypass form protection and must independently
	// authenticate sensitive endpoints.
	Public, API *http.ServeMux
	// CORS lets pages on other sites call some of the Public and API routes.
	CORS []CORS
	// Wrap adds a handler around every browser route, such as a request limit. It
	// runs inside form protection. Passing Handler a mux that is already wrapped
	// hides its routes from grail routes and the development error page.
	Wrap func(http.Handler) http.Handler
	// NotFound and InternalServerError are trusted static HTML. Empty strings
	// keep the plain text defaults.
	NotFound, InternalServerError string
	// Uploads limits concurrent uploads inside browser form protection.
	Uploads *UploadLimit
	Scripts *ScriptPolicy
	Forms   FormProtection
	// Health serves GET and HEAD /up and /up.json before host and proxy checks.
	Health bool
	// Ready serves GET and HEAD /ready before host and proxy checks. A load balancer
	// sends no requests to a process whose check fails, so ask what every page needs,
	// such as the database. It has two seconds. Its answer is shared for a second, and
	// its error is only reported.
	Ready func(context.Context) error
	// Release is added to the answer of /ready, for anyone to read.
	Release string
	// DisableCSP omits the app policy when the deployment supplies its own.
	DisableCSP bool
}

// Handler validates deployment settings at startup. Request IDs are assigned
// before rejection. Only accepted hosts reach proxy and form processing.
// If API is set, pass a *http.ServeMux or the result of Routes.Handler.
// Register every route first. The development server lists them from here.
// Pass nil to serve only Public or API routes.
func (a App) Handler(mux http.Handler) (http.Handler, error) {
	getenv := a.environment()
	next, err := a.routes(mux, getenv)
	if err != nil {
		return nil, err
	}
	next, err = deployment(next, getenv)
	if err != nil {
		return nil, err
	}
	if a.Health {
		next = withHealth(next)
	}
	if a.Ready != nil {
		next = (&readiness{check: a.Ready, release: a.Release}).handler(next)
	}
	next = a.securityHeaders(reportErrors(next, getenv))
	next = RequestIDs(deverror.Handler(next, getenv(deverror.Env)))
	return appHandler{next, func() ([]deverror.Route, bool) { return a.known(mux) }, func(r *http.Request) bool { return a.answers(mux, r) }}, nil
}

// Snapshot the settings once so request logging follows the policy
// validated at startup, even if the process environment changes later.
func (a App) environment() func(string) string {
	var settings map[string]string
	if a.Env != nil {
		settings = make(map[string]string)
		for _, key := range []string{"GRAIL_ENV", "GRAIL_DEBUG_ERRORS", "GRAIL_RELOAD_VIEWS", deverror.Env, "GRAIL_TRUSTED_PROXIES", "GRAIL_ALLOWED_HOSTS"} {
			settings[key] = a.Env(key)
		}
	}
	return func(key string) string { return settings[key] }
}

func (a App) routes(mux http.Handler, getenv func(string) string) (http.Handler, error) {
	if mux == nil {
		if a.Public == nil && a.API == nil {
			return nil, fmt.Errorf("web: missing app handler")
		}
		mux = http.NewServeMux()
	}
	var groups []RouteGroup
	if a.API != nil {
		switch m := mux.(type) {
		case *http.ServeMux:
			groups = []RouteGroup{NewRoutes(m)}
		case orderedRoutes:
			groups = m.groups
		default:
			return nil, fmt.Errorf("web: API requires a browser *http.ServeMux or Routes.Handler")
		}
		mux = orderedRoutes{api: a.API, groups: groups}
	}
	list := func(next http.Handler) http.Handler { return next }
	var explain func(http.ResponseWriter, *http.Request, *formRefusal)
	if getenv(deverror.Env) != "" {
		mux = a.explainMisses(mux)
		if routes, ok := mux.(orderedRoutes); ok {
			list, explain = routes.list, routes.explainRefusal
		}
	}
	if a.Wrap != nil {
		if m, ok := mux.(*http.ServeMux); ok && a.NotFound != "" {
			mux = NewRoutes(m).Handler() // Only Routes sends the page for an unmatched path.
		}
		if mux = a.Wrap(mux); mux == nil {
			return nil, fmt.Errorf("web: Wrap returned no handler")
		}
	}
	next, err := a.browserHandler(mux, explain)
	if err != nil {
		return nil, err
	}
	if a.API != nil {
		next = routeOutsideForms(a.API, groups, next)
	}
	if a.Public != nil {
		next = routeOutsideForms(a.Public, nil, next)
	}
	if next, err = a.allowSites(groups, next); err != nil {
		return nil, err
	}
	return list(next), nil
}

// explainMisses gives the development server the routes to list. A handler
// that is not a mux decides for itself what a missing route is.
func (a App) explainMisses(mux http.Handler) http.Handler {
	if m, ok := mux.(*http.ServeMux); ok {
		mux = NewRoutes(m).Handler()
	}
	routes, ok := mux.(orderedRoutes)
	if !ok {
		return mux
	}
	known, readable := routes.registered(a)
	routes.known, routes.unreadable = known, !readable
	return routes
}

func (a App) securityHeaders(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("X-Content-Type-Options", "nosniff")
		w.Header().Set("X-Frame-Options", "DENY")
		w.Header().Set("Referrer-Policy", "strict-origin-when-cross-origin")
		if !a.DisableCSP {
			w.Header().Set("Content-Security-Policy", framePolicy+"object-src 'none'; base-uri 'self'")
		}
		next.ServeHTTP(w, r)
	})
}

// browserHandler assembles the layers that independently authenticated API
// endpoints must bypass. Host and proxy checks apply to both paths.
func (a App) browserHandler(mux http.Handler, explain func(http.ResponseWriter, *http.Request, *formRefusal)) (http.Handler, error) {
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
	return a.Forms.handler(next, explain), nil
}
