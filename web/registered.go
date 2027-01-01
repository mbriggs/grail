package web

import (
	"cmp"
	"net/http"
	"reflect"
	"slices"
	"strings"
	"weak"

	"github.com/mbriggs/grail/internal/deverror"
)

// maxRegistered is how many bytes of patterns fit in a response header.
const maxRegistered = 128 << 10

// registered lists the routes on each mux for the development server.
// ServeMux has no method for this. Recording them in Routes would miss the
// handlers that apps add to a mux directly, so read its routing tree. If a Go
// release changes that tree, ok is false or TestRegistered fails.
func registered(muxes ...*http.ServeMux) (found []deverror.Route, ok bool) {
	for _, mux := range muxes {
		if mux == nil {
			continue
		}
		tree := reflect.ValueOf(mux).Elem().FieldByName("tree")
		// A missing field would hide some routes, so list none.
		for _, name := range []string{"pattern", "children", "multiChild", "emptyChild"} {
			if tree.Kind() != reflect.Struct || !tree.FieldByName(name).IsValid() {
				return nil, false
			}
		}
		for _, pattern := range appendPatterns(nil, tree, 0) {
			route := deverror.Route{Pattern: pattern.text, Handler: handlerName(mux, pattern.text), Site: pattern.site}
			if site, known := routeSites.Load(routeKey{weak.Make(mux), pattern.text}); known {
				route.Site = site.(string)
			}
			found = append(found, route)
		}
	}
	return sortRoutes(found), true
}

func sortRoutes(routes []deverror.Route) []deverror.Route {
	slices.SortFunc(routes, func(a, b deverror.Route) int {
		return cmp.Or(cmp.Compare(a.Pattern, b.Pattern), cmp.Compare(a.Handler, b.Handler))
	})
	return slices.Compact(routes)
}

type registration struct{ text, site string }

func appendPatterns(found []registration, v reflect.Value, depth int) []registration {
	// Each path segment takes a few levels. Stop if a new layout has a cycle.
	if depth > 1000 {
		return found
	}
	depth++
	if v.Kind() == reflect.Pointer {
		v = v.Elem()
	}
	if v.Kind() == reflect.Slice {
		for i := range v.Len() {
			found = appendPatterns(found, v.Index(i), depth)
		}
	}
	if v.Kind() == reflect.Map {
		for entries := v.MapRange(); entries.Next(); {
			found = appendPatterns(found, entries.Value(), depth)
		}
	}
	if v.Kind() != reflect.Struct {
		return found
	}
	if text := v.FieldByName("str"); text.Kind() == reflect.String {
		// Go keeps this for its message about conflicting patterns.
		site := ""
		if at := v.FieldByName("loc"); at.Kind() == reflect.String {
			site = at.String()
		}
		return append(found, registration{text.String(), site})
	}
	// Follow only the tree. A handler can hold anything.
	for _, name := range []string{"pattern", "children", "multiChild", "emptyChild", "s", "m", "value"} {
		found = appendPatterns(found, v.FieldByName(name), depth)
	}
	return found
}

// registered includes every group and marks the prefix that
// Routes.PrefixedMember checks outside its mux.
func (routes orderedRoutes) registered(a App) ([]deverror.Route, bool) {
	muxes := []*http.ServeMux{a.Public, routes.api}
	var extra []deverror.Route
	if a.Health {
		extra = []deverror.Route{{Pattern: "GET /up"}, {Pattern: "GET /up.json"}}
	}
	if a.Ready != nil {
		extra = append(extra, deverror.Route{Pattern: "GET /ready"})
	}
	for _, group := range routes.groups {
		switch g := group.(type) {
		case Routes:
			muxes = append(muxes, g.mux)
		case prefixedMember:
			members, ok := registered(g.mux)
			if !ok {
				return nil, false
			}
			for _, route := range members {
				at := strings.LastIndex(route.Pattern, "/") + 1
				route.Pattern = route.Pattern[:at] + g.prefix + route.Pattern[at:]
				extra = append(extra, route)
			}
		}
	}
	known, ok := registered(muxes...)
	if !ok {
		return nil, false
	}
	// Grail answers its health routes first, even if the app has its own.
	known = slices.DeleteFunc(known, func(k deverror.Route) bool {
		return slices.ContainsFunc(extra, func(e deverror.Route) bool { return k.Pattern == e.Pattern })
	})
	return sortRoutes(append(known, extra...)), true
}

// appHandler lets webtest list an application's routes.
type appHandler struct {
	http.Handler
	routes  func() ([]deverror.Route, bool)
	answers func(*http.Request) bool
}

// RegisteredRoutes is for webtest.Routes. It returns false if a handler hides its routes.
func (h appHandler) RegisteredRoutes() ([]deverror.Route, bool) { return h.routes() }

// Answers is for webtest.Session.AssertRoutes. It reports whether the request of a form or
// link reaches a route, without running it.
func (h appHandler) Answers(r *http.Request) bool { return h.answers(r) }

// answers follows App.routes: a form's _method counts only once Public and API have passed.
func (a App) answers(mux http.Handler, r *http.Request) bool {
	var groups []RouteGroup
	switch m := mux.(type) {
	case *http.ServeMux:
		groups = []RouteGroup{NewRoutes(m)}
	case orderedRoutes:
		groups = m.groups
	}
	takes := func(direct *http.ServeMux) bool {
		if direct == nil {
			return false
		}
		_, pattern := direct.Handler(r)
		return pattern != ""
	}
	if get := r.Method == http.MethodGet; get && a.Health && (r.URL.Path == "/up" || r.URL.Path == "/up.json") || get && a.Ready != nil && r.URL.Path == "/ready" {
		return true
	}
	if takes(a.Public) {
		return true
	}
	// A browser route for the POST itself keeps the form from the API.
	if first, _ := matchRoute(groups, r, nil); first == nil && takes(a.API) {
		return true
	}
	if r.Method == http.MethodPost && !applyFormMethod(r) {
		return false
	}
	found, _ := matchRoute(groups, r, nil)
	return found != nil
}

func (a App) known(mux http.Handler) ([]deverror.Route, bool) {
	switch m := mux.(type) {
	case nil:
		return orderedRoutes{api: a.API}.registered(a)
	case *http.ServeMux:
		return orderedRoutes{api: a.API, groups: []RouteGroup{NewRoutes(m)}}.registered(a)
	case orderedRoutes:
		m.api = a.API
		return m.registered(a)
	default:
		return nil, false
	}
}

// attachMiss tells the development server that no route took the request.
// A matched handler's own 404 never reaches it.
func (routes orderedRoutes) attachMiss(w http.ResponseWriter, r *http.Request) {
	routes.attachRoutes(w, r, "No route")
}

func (routes orderedRoutes) attachRoutes(w http.ResponseWriter, r *http.Request, title string) {
	if deverror.Wanted(r.Context()) {
		deverror.Attach(r.Context(), w, routes.detail(r, title))
	}
}

func (routes orderedRoutes) detail(r *http.Request, title string) deverror.Detail {
	d := deverror.Detail{Title: title, Method: r.Method, RequestID: RequestID(r.Context()), Routes: routes.known, NoRoutes: routes.unreadable}
	fits := func(routes []deverror.Route) int {
		size := 0
		return slices.IndexFunc(routes, func(route deverror.Route) bool {
			size += len(route.Pattern) + len(route.Handler) + len(route.Site)
			return size > maxRegistered
		})
	}
	if fits(d.Routes) >= 0 {
		// The patterns matter most, so drop everything else first.
		d.Routes = make([]deverror.Route, 0, len(routes.known))
		for _, route := range routes.known {
			d.Routes = append(d.Routes, deverror.Route{Pattern: route.Pattern})
		}
	}
	if end := fits(d.Routes); end >= 0 {
		d.Routes, d.MoreRoutes = d.Routes[:end], true
	}
	return d
}

// list answers the development server's own page of routes. Other clients
// reach the app as usual.
func (routes orderedRoutes) list(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodGet || r.URL.Path != deverror.RoutesPath || !deverror.Wanted(r.Context()) {
			next.ServeHTTP(w, r)
			return
		}
		routes.attachRoutes(w, r, "Routes")
		http.NotFound(w, r)
	})
}
