package web

import (
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"path"
	"slices"
	"strings"
)

// CORS lets pages on other sites call Public and API routes. Browser routes stay closed,
// and Grail never allows cookies.
//
//	CORS: []web.CORS{{Paths: []string{"/custom/"}, Origins: []string{"https://shop.example"}, Headers: []string{"Idempotency-Key"}}},
//
// Grail answers preflight requests. It refuses a write from a site that isn't listed
// with a 403. A read is only kept from that site's scripts, since an image or a link can
// load it anyway. A program that isn't a browser sends no Origin and gets through, so
// this doesn't replace authentication.
type CORS struct {
	// Paths are exact, or cover all below them if they end with a slash.
	Paths []string
	// Origins are a scheme, a host and an optional port, such as "https://shop.example".
	Origins []string
	// AllowOrigin allows more of them, such as any port in development.
	AllowOrigin func(origin string) bool
	// Headers can be sent as well as Content-Type.
	Headers []string
	// Expose lets scripts read more headers than Retry-After.
	Expose []string
}

// preflightAge is how long, in seconds, a browser remembers an answer.
const preflightAge = "600"

func (c CORS) check() error {
	if len(c.Paths) == 0 || len(c.Origins) == 0 && c.AllowOrigin == nil {
		return errors.New("web: CORS needs Paths, and Origins or AllowOrigin")
	}
	for _, p := range c.Paths {
		if cleanPath(p) != p || strings.ContainsAny(p, "{}*?#%") {
			return fmt.Errorf("web: CORS path %q must start with a slash, be clean and have no wildcard or escape", p)
		}
	}
	for _, origin := range c.Origins {
		if canonicalOrigin(origin) == "" {
			return fmt.Errorf("web: CORS origin %q must be a scheme and a host, such as https://shop.example, with no wildcard, path or final slash", origin)
		}
	}
	for _, name := range slices.Concat(c.Headers, c.Expose) {
		if !httpToken(name) || name == "*" {
			return fmt.Errorf("web: CORS header %q isn't a header name", name)
		}
	}
	return nil
}

// httpToken reports whether HTTP allows a header or a method with this name.
func httpToken(name string) bool {
	return name != "" && !strings.ContainsFunc(name, func(r rune) bool {
		return (r < '0' || r > '9') && (r < 'A' || r > 'Z') && (r < 'a' || r > 'z') && !strings.ContainsRune("!#$%&'*+-.^_`|~", r)
	})
}

func covers(paths []string, at string) bool {
	return slices.ContainsFunc(paths, func(p string) bool {
		return p == at || strings.HasSuffix(p, "/") && strings.HasPrefix(at, p)
	})
}

// cleanPath is how ServeMux reads a path before it picks a route.
func cleanPath(p string) string {
	clean := path.Clean("/" + p)
	if clean != "/" && strings.HasSuffix(p, "/") {
		clean += "/"
	}
	return clean
}

// routePath decodes the path that ServeMux routes on. An escaped slash stays inside its
// segment there, so keep it escaped.
func routePath(r *http.Request) string {
	segments := strings.Split(cleanPath(r.URL.EscapedPath()), "/")
	for i, segment := range segments {
		if text, err := url.PathUnescape(segment); err == nil && !strings.Contains(text, "/") {
			segments[i] = text
		}
	}
	return strings.Join(segments, "/")
}

// canonicalOrigin returns "" for anything but a web origin, such as "null".
func canonicalOrigin(origin string) string {
	u, err := url.Parse(origin)
	if err != nil || u.Scheme != "http" && u.Scheme != "https" || u.Hostname() == "" || strings.Contains(u.Host, "*") || strings.HasSuffix(u.Host, ":") || !strings.EqualFold(origin, u.Scheme+"://"+u.Host) {
		return ""
	}
	host := strings.ToLower(u.Host)
	if port := u.Port(); port == "" || u.Scheme == "http" && port == "80" || u.Scheme == "https" && port == "443" {
		host = strings.TrimSuffix(host, ":"+port)
	}
	return u.Scheme + "://" + host
}

func (c CORS) allows(origin string) bool {
	known := canonicalOrigin(origin)
	if known == "" {
		return false
	}
	return slices.ContainsFunc(c.Origins, func(o string) bool { return canonicalOrigin(o) == known }) || c.AllowOrigin != nil && c.AllowOrigin(origin)
}

func sameOrigin(r *http.Request, origin string) bool {
	scheme := "http://"
	if IsHTTPS(r) {
		scheme = "https://"
	}
	known := canonicalOrigin(origin)
	return known != "" && known == canonicalOrigin(scheme+r.Host)
}

// allowSites runs outside error reporting, so that a script can read an error too.
func (a App) allowSites(groups []RouteGroup, next http.Handler) (http.Handler, error) {
	if len(a.CORS) == 0 {
		return next, nil
	}
	if a.Public == nil && a.API == nil {
		return nil, errors.New("web: CORS covers only Public and API routes, and the app has none")
	}
	for i, c := range a.CORS {
		if err := c.check(); err != nil {
			return nil, err
		}
		for _, other := range a.CORS[:i] {
			for _, at := range c.Paths {
				if covers(other.Paths, at) || slices.ContainsFunc(other.Paths, func(p string) bool { return covers(c.Paths, p) }) {
					return nil, fmt.Errorf("web: CORS path %q overlaps another entry", at)
				}
			}
		}
	}
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		at := routePath(r)
		i := slices.IndexFunc(a.CORS, func(c CORS) bool { return covers(c.Paths, at) })
		if i < 0 {
			next.ServeHTTP(w, r)
			return
		}
		// A cache must not give one site the answer for another.
		w.Header().Add("Vary", "Origin")
		if a.CORS[i].answer(w, r, func(r *http.Request) bool { return a.outsideForms(groups, r) }) {
			return
		}
		next.ServeHTTP(w, r)
	}), nil
}

// outsideForms reports whether a Public or API route takes a request.
func (a App) outsideForms(groups []RouteGroup, r *http.Request) bool {
	if a.Public != nil {
		if _, pattern := a.Public.Handler(r); pattern != "" {
			return true
		}
	}
	if a.API == nil {
		return false
	}
	_, pattern := a.API.Handler(r)
	browser, _ := matchRoute(groups, r, nil)
	return pattern != "" && browser == nil
}

// answer sets the headers for a request, and reports whether it was a preflight or
// refused.
func (c CORS) answer(w http.ResponseWriter, r *http.Request, routed func(*http.Request) bool) bool {
	// Two of them make a value that no list has.
	origin := strings.Join(r.Header.Values("Origin"), ",")
	if method := r.Header.Get("Access-Control-Request-Method"); r.Method == http.MethodOptions && origin != "" && method != "" {
		return c.preflight(w, r, origin, method, routed)
	}
	if !routed(r) || sameOrigin(r, origin) {
		return false
	}
	if c.allows(origin) {
		h := w.Header()
		h.Set("Access-Control-Allow-Origin", origin)
		h.Set("Access-Control-Expose-Headers", strings.Join(append([]string{"Retry-After"}, c.Expose...), ", "))
		return false
	}
	switch r.Method {
	case http.MethodGet, http.MethodHead, http.MethodOptions:
		return false
	}
	if origin == "" {
		// A program that isn't a browser sends neither header.
		switch strings.Join(r.Header.Values("Sec-Fetch-Site"), ",") {
		case "", "same-origin", "none":
			return false
		}
	}
	refuseSite(w)
	return true
}

func refuseSite(w http.ResponseWriter) {
	http.Error(w, "This site isn't allowed to make this request.", http.StatusForbidden)
}

func (c CORS) preflight(w http.ResponseWriter, r *http.Request, origin, method string, routed func(*http.Request) bool) bool {
	h := w.Header()
	h.Add("Vary", "Access-Control-Request-Method")
	switch strings.ToUpper(method) {
	case http.MethodConnect, http.MethodTrace, "TRACK":
		refuseSite(w)
		return true
	}
	if !httpToken(method) {
		refuseSite(w)
		return true
	}
	asked := r.WithContext(r.Context())
	asked.Method = method
	if !routed(asked) {
		return false
	}
	if !c.allows(origin) && !sameOrigin(r, origin) {
		refuseSite(w)
		return true
	}
	h.Set("Access-Control-Allow-Origin", origin)
	h.Set("Access-Control-Allow-Methods", method)
	h.Set("Access-Control-Allow-Headers", strings.Join(append([]string{"Content-Type"}, c.Headers...), ", "))
	h.Set("Access-Control-Max-Age", preflightAge)
	w.WriteHeader(http.StatusNoContent)
	return true
}
