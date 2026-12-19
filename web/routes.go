package web

import (
	"fmt"
	"net/http"
	"net/url"
	"regexp"
	"slices"
	"strconv"
	"strings"
)

// Actions selects the routes to expose. Nil handlers register nothing.
// Update accepts PATCH and PUT. Index belongs to plural resources only.
type Actions struct {
	Index, New, Create, Show, Edit, Update, Destroy http.HandlerFunc
	custom                                          map[string]http.HandlerFunc
}

// Paths builds links for forms and redirects from a resolved collection
// path and an int64 ID. Use Routes to expand and escape wildcard values.
type Paths string

func (p Paths) New() string          { return newPath(string(p)) }
func (p Paths) Show(id int64) string { return string(p) + "/" + strconv.FormatInt(id, 10) }
func (p Paths) Edit(id int64) string { return editPath(p.Show(id)) }

// Nested builds a collection beneath one member. Pass a literal resource
// name from the route file. Use Routes.CollectionPath for wildcard values.
func (p Paths) Nested(id int64, resource string) Paths {
	if resource == "" || resource == "." || resource == ".." || url.PathEscape(resource) != resource {
		panic("web: expected a literal resource name")
	}
	return Paths(p.Show(id) + "/" + resource)
}

func newPath(collection string) string { return collection + "/new" }
func editPath(member string) string    { return member + "/edit" }

// Routes registers ordinary ServeMux patterns. Nesting starts at the
// member path. Each child keeps the parameter names of its ancestors.
type Routes struct {
	mux                *http.ServeMux
	collection, member string
}

// NewRoutes starts at the root of mux. Invalid declarations panic at
// setup time, as with ServeMux.HandleFunc.
func NewRoutes(mux *http.ServeMux) Routes { return Routes{mux: mux} }

var routeParam = regexp.MustCompile(`^[\pL_][\pL\p{Nd}_]*$`)

func checkSegment(base, part string) {
	if strings.HasPrefix(part, "{") && strings.HasSuffix(part, "}") {
		if !routeParam.MatchString(part[1:len(part)-1]) || strings.Contains(base, "/"+part) {
			panic("web: invalid or duplicate route parameter " + part)
		}
		return
	}
	if part == "" || part == "." || part == ".." || strings.ContainsAny(part, "{}?#% \t\n\r") {
		panic("web: invalid route segment " + part)
	}
}

// Scope adds a relative path without registering any handlers.
// It can contain named single-segment ServeMux wildcards.
func (r Routes) Scope(path string) Routes {
	base := r.member
	for part := range strings.SplitSeq(path, "/") {
		checkSegment(base, part)
		base += "/" + part
	}
	return Routes{mux: r.mux, collection: base, member: base}
}

// Resources registers a collection and its members. Use a distinct
// parameter for each level, e.g. rooms/{room}/messages/{message}.
func (r Routes) Resources(path, param string, a Actions) Routes {
	child := r.Scope(path)
	wildcard := "{" + param + "}"
	checkSegment(child.member, wildcard)
	child.member += "/" + wildcard
	child.register(a)
	return child
}

// Resource addresses one object within the current scope, without a new ID.
func (r Routes) Resource(path string, a Actions) Routes {
	if a.Index != nil {
		panic("web: singular resource has no index")
	}
	child := r.Scope(path)
	child.register(a)
	return child
}

func (r Routes) register(a Actions) {
	add := func(method, path string, h http.HandlerFunc) {
		if h != nil {
			r.mux.HandleFunc(method+" "+path, h)
		}
	}
	add("GET", r.collection, a.Index)
	add("GET", newPath(r.collection), a.New)
	add("POST", r.collection, a.Create)
	add("GET", r.member, a.Show)
	add("GET", editPath(r.member), a.Edit)
	add("PATCH", r.member, a.Update)
	add("PUT", r.member, a.Update)
	add("DELETE", r.member, a.Destroy)
}

// Member registers a custom action relative to one member.
func (r Routes) Member(method, path string, h http.HandlerFunc) {
	r.mux.HandleFunc(method+" "+r.Scope(path).member, h)
}

// Collection registers a custom action without a member parameter.
func (r Routes) Collection(method, path string, h http.HandlerFunc) {
	r.member = r.collection
	r.Member(method, path, h)
}

// Path builds the member or singleton URL path with one value per
// wildcard, in nesting order. Values are raw, unescaped path segments.
func (r Routes) Path(values ...string) (string, error) {
	return expandPath(r.member, values)
}

// CollectionPath builds the index or create path.
func (r Routes) CollectionPath(values ...string) (string, error) {
	return expandPath(r.collection, values)
}

// NewPath builds the path for the new form.
func (r Routes) NewPath(values ...string) (string, error) {
	return expandPath(newPath(r.collection), values)
}

// EditPath builds the path for the edit form.
func (r Routes) EditPath(values ...string) (string, error) {
	return expandPath(editPath(r.member), values)
}

func expandPath(pattern string, values []string) (string, error) {
	parts := strings.Split(pattern, "/")
	for i, part := range parts {
		if !strings.HasPrefix(part, "{") {
			continue
		}
		if len(values) == 0 || values[0] == "" || values[0] == "." || values[0] == ".." {
			return "", fmt.Errorf("web: invalid or missing path segment %s", part)
		}
		parts[i] = url.PathEscape(values[0])
		values = values[1:]
	}
	if len(values) != 0 {
		return "", fmt.Errorf("web: too many path segments for %s", pattern)
	}
	if pattern == "" {
		return "/", nil
	}
	return strings.Join(parts, "/"), nil
}

// RouteGroup participates in OrderedRoutes. Use Routes directly or
// create a constrained group with Routes.PrefixedMember.
type RouteGroup interface {
	muxFor(*http.Request) *http.ServeMux
}

func (r Routes) muxFor(*http.Request) *http.ServeMux { return r.mux }

type prefixedMember struct {
	mux    *http.ServeMux
	prefix string
}

// PrefixedMember returns a separate group for a member action whose
// final segment has a literal prefix, such as "@{message}". Include
// the group in OrderedRoutes. PathValue contains only the suffix.
func (r Routes) PrefixedMember(method, segment string, h http.HandlerFunc) RouteGroup {
	prefix, tail, ok := strings.Cut(segment, "{")
	if !ok || prefix == "" || strings.Contains(prefix, "/") || h == nil {
		panic("web: expected a prefix, wildcard and handler")
	}
	checkSegment("", prefix)
	checkSegment(r.member, "{"+tail)
	name := strings.TrimSuffix(tail, "}")
	group := prefixedMember{mux: http.NewServeMux(), prefix: prefix}
	group.mux.HandleFunc(method+" "+r.member+"/{"+tail, func(w http.ResponseWriter, req *http.Request) {
		req.SetPathValue(name, strings.TrimPrefix(req.PathValue(name), prefix))
		h(w, req)
	})
	return group
}

// Split before unescaping, just like ServeMux. An encoded slash within
// a wildcard cannot introduce another segment.
func (r prefixedMember) muxFor(req *http.Request) *http.ServeMux {
	path := req.URL.EscapedPath()
	last, err := url.PathUnescape(path[strings.LastIndexByte(path, '/')+1:])
	if err != nil || len(last) <= len(r.prefix) || !strings.HasPrefix(last, r.prefix) {
		return nil
	}
	return r.mux
}

// OrderedRoutes tries groups in order for crossing patterns that
// cannot share a mux. The first matching group owns the response, even if
// its handler returns 404. Within a group normal ServeMux precedence applies.
func OrderedRoutes(first, second RouteGroup, rest ...RouteGroup) http.Handler {
	return orderedRoutes(append([]RouteGroup{first, second}, rest...), nil)
}

// BrowserRoutes applies protect to the browser groups in order. A matching
// API endpoint runs outside protect only when no browser route matches the
// original method and path. The API must authenticate requests independently.
// Method overrides inside protect can only reach browser actions.
func BrowserRoutes(protect func(http.Handler) http.Handler, api Routes, first RouteGroup, rest ...RouteGroup) http.Handler {
	groups := append([]RouteGroup{first}, rest...)
	browser := protect(orderedRoutes(groups, api.mux))
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, pattern := api.mux.Handler(r)
		if pattern != "" {
			if mux, _ := matchRoute(groups, r, nil); mux == nil {
				api.mux.ServeHTTP(w, r)
				return
			}
		}
		browser.ServeHTTP(w, r)
	})
}

func matchRoute(groups []RouteGroup, r *http.Request, misses []http.Handler) (*http.ServeMux, []http.Handler) {
	for _, group := range groups {
		mux := group.muxFor(r)
		if mux == nil {
			continue
		}
		h, pattern := mux.Handler(r)
		if pattern != "" {
			return mux, nil
		}
		if misses != nil {
			misses = append(misses, h)
		}
	}
	return nil, misses
}

func orderedRoutes(groups []RouteGroup, api *http.ServeMux) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mux, misses := matchRoute(groups, r, make([]http.Handler, 0, 4))
		if mux != nil {
			// Only ServeHTTP installs Pattern and wildcard captures.
			mux.ServeHTTP(w, r)
			return
		}
		// Include API methods in Allow. Never invoke an API action here:
		// the browser stack may have changed the method.
		if api != nil {
			if h, pattern := api.Handler(r); pattern == "" {
				misses = append(misses, h)
			}
		}
		routeMiss(w, r, misses)
	})
}

func routeMiss(w http.ResponseWriter, r *http.Request, misses []http.Handler) {
	// Only ServeMux-generated handlers remain. Ask them for Allow so
	// custom methods and implicit HEAD work without a verb registry.
	var allow []string
	firstStatus := http.StatusNotFound
	for i, h := range misses {
		out := &buffer{header: make(http.Header)}
		h.ServeHTTP(out, r)
		if i == 0 {
			firstStatus = out.status
		}
		if methods := out.header.Get("Allow"); methods != "" {
			allow = append(allow, strings.Split(methods, ", ")...)
		}
	}
	if len(allow) == 0 && firstStatus == http.StatusNotFound && writeErrorPage(w, r, firstStatus) {
		return
	}
	if len(misses) == 0 {
		http.NotFound(w, r)
		return
	}
	if len(allow) == 0 {
		// Includes canonical redirects for otherwise unmatched paths.
		misses[0].ServeHTTP(w, r)
		return
	}
	slices.Sort(allow)
	w.Header().Set("Allow", strings.Join(slices.Compact(allow), ", "))
	http.Error(w, http.StatusText(http.StatusMethodNotAllowed), http.StatusMethodNotAllowed)
}
