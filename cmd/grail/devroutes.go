package main

import (
	"cmp"
	"net/http"
	"net/url"
	"slices"
	"strconv"
	"strings"
	"unicode/utf8"

	"github.com/mbriggs/grail/internal/deverror"
)

// routeRow is one path with every method the app accepts there.
type routeRow struct {
	Path    string
	Link    string // Set when the path can be opened as it is.
	Methods []string
	Actions []routeAction
	Sites   []routeHandler // Where the app sets up this path.
}

// routeAction is one handler on a path, with the methods that reach it.
type routeAction struct {
	Handler routeHandler
	Methods []string
}

// routeMiss is what the page shows when no route took the request.
type routeMiss struct {
	Setup   *excerpt   // The generated file that sets up routes.
	Near    []routeRow // For a wrong method, the methods this path accepts.
	Rows    []routeRow
	Routes  []reportRoute
	Method  string
	Problem string // Set when Grail refused the form before it looked for a route.
	Allowed bool   // The path exists under another method.
	Form    bool   // The browser needs _method to send an accepted method.
	More    bool   // The app has more routes than it could send.
	Unknown bool   // The app could not read its routes.
	Sited   bool   // At least one row says where it is set up.
	Listed  bool   // The developer asked for the list. No request failed.
}

// explainMiss adds the routes to the page. It returns a title and the problem.
// The app already worked out the allowed methods, so it doesn't guess them.
func (s appSource) explainMiss(b *buildStatus, d deverror.Detail, allowed string) (title, problem string) {
	m := s.listRoutes(d)
	b.Miss = m
	path := b.Request.Path
	if allowed == "" {
		m.Near = nearRows(m.Rows, path, d.Method)
		return "No route", "No route matches " + d.Method + " " + path
	}
	m.Allowed = true
	allow := strings.Split(allowed, ", ")
	slices.SortFunc(allow, compareMethods)
	m.Near = []routeRow{{Path: path, Methods: allow}}
	m.Form = d.Method == http.MethodPost && slices.ContainsFunc(allow, func(method string) bool {
		return method == http.MethodPatch || method == http.MethodPut || method == http.MethodDelete
	})
	return "Wrong method", path + " doesn't accept " + d.Method
}

// explainRefusal says why Grail refused a form. Its address can be wrong too.
func (s appSource) explainRefusal(b *buildStatus, d deverror.Detail, resp *http.Response) {
	b.Help, b.Repeat = d.Help, false
	b.Request = describeRequest(resp, d.Route, d)
	if b.Request == nil {
		return
	}
	if d.Method != "" {
		_, problem := s.explainMiss(b, d, d.Allow)
		b.Miss.Problem = problem
	}
	b.Form = b.Request.sender(cmp.Or(resp.Request.Header.Get("X-Forwarded-Proto"), "http") + "://" + resp.Request.Host)
}

// sender links to the page that sent a form, unless it has another origin or
// part of its address is hidden.
func (r *requestInfo) sender(origin string) string {
	at := slices.IndexFunc(r.Headers, func(f field) bool { return f.Name == "Referer" })
	if at < 0 || hidesValue(r.Headers[at].Value) || r.Headers[at].Truncated {
		return ""
	}
	u, err := url.Parse(r.Headers[at].Value)
	if err != nil || u.Scheme+"://"+u.Host != origin || strings.HasPrefix(u.Path, "//") {
		return ""
	}
	return cmp.Or(u.RequestURI(), "/")
}

// longerRows finds routes that end with the address, such as /me/profile for
// /profile.
func longerRows(rows []routeRow, want []string, method string) []routeRow {
	var near []routeRow
	for _, row := range rows {
		have := strings.Split(strings.Trim(row.path(), "/"), "/")
		extra := len(have) - len(want)
		if extra < 1 || extra > 2 || want[0] == "" || len(near) == 3 || !strings.HasPrefix(row.Path, "/") || !row.accepts(method) {
			continue
		}
		if tail := have[extra:]; !slices.Equal(tail, want) {
			continue
		}
		near = append(near, row)
	}
	return near
}

func (s appSource) listRoutes(d deverror.Detail) *routeMiss {
	m := &routeMiss{Method: d.Method, More: d.MoreRoutes, Unknown: d.NoRoutes, Setup: s.excerpt("web/routes.go", 1, 0)}
	find := handlers{source: s, packages: map[string]map[string]place{}}
	for _, route := range d.Routes {
		h, site := find.find(route.Handler), s.site(route.Site)
		method, path := splitPattern(route.Pattern)
		m.Routes = append(m.Routes, reportRoute{Pattern: route.Pattern, Method: method, Path: path, Handler: h.Name, File: h.File, Line: h.Line, SetupFile: site.File, SetupLine: site.Line})
	}
	m.Rows = routeRows(d.Routes)
	for i := range m.Rows {
		sites := m.Rows[i].Sites[:0]
		for _, site := range m.Rows[i].Sites {
			if site = s.site(site.Name); site.File != "" && !slices.Contains(sites, site) {
				sites, m.Sited = append(sites, site), true
			}
		}
		m.Rows[i].Sites = sites
		for j := range m.Rows[i].Actions {
			h := &m.Rows[i].Actions[j].Handler
			*h = find.find(h.Name)
		}
	}
	return m
}

// site turns a registration's file and line into a link. It returns nothing
// for a file outside the app.
func (s appSource) site(at string) routeHandler {
	colon := strings.LastIndex(at, ":")
	if colon < 0 {
		return routeHandler{}
	}
	line, err := strconv.Atoi(at[colon+1:])
	if err != nil {
		return routeHandler{}
	}
	opened, file := s.open(at[:colon])
	if opened == nil {
		return routeHandler{}
	}
	if err := opened.Close(); err != nil {
		return routeHandler{}
	}
	return routeHandler{File: file, Line: line, Link: s.link(file, line)}
}

// methodOrder lists methods the way people read a resource. Others follow.
var methodOrder = []string{"Any", "GET", "POST", "PATCH", "PUT", "DELETE"}

func compareMethods(a, b string) int {
	place := func(method string) int {
		if at := slices.Index(methodOrder, method); at >= 0 {
			return at
		}
		return len(methodOrder)
	}
	return cmp.Or(cmp.Compare(place(a), place(b)), cmp.Compare(a, b))
}

// splitPattern separates the method as ServeMux does. A path can hold spaces.
func splitPattern(pattern string) (method, path string) {
	if at := strings.IndexAny(pattern, " \t"); at >= 0 {
		return pattern[:at], strings.TrimLeft(pattern[at:], " \t")
	}
	return "Any", pattern
}

func routeRows(routes []deverror.Route) []routeRow {
	var rows []routeRow
	for _, route := range routes {
		method, path := splitPattern(route.Pattern)
		at := slices.IndexFunc(rows, func(r routeRow) bool { return r.Path == path })
		if at < 0 {
			at = len(rows)
			rows = append(rows, routeRow{Path: path})
		}
		if route.Site != "" {
			rows[at].Sites = append(rows[at].Sites, routeHandler{Name: route.Site})
		}
		rows[at].Actions = append(rows[at].Actions, routeAction{Handler: routeHandler{Name: route.Handler}, Methods: []string{method}})
	}
	for i := range rows {
		rows[i].settle()
		if row := &rows[i]; row.opens() && !strings.Contains(row.path(), "{") {
			row.Link = filledPath(row.path(), nil)
		}
	}
	slices.SortStableFunc(rows, func(a, b routeRow) int { return cmp.Compare(a.path(), b.path()) })
	return rows
}

// settle orders the methods and joins the ones that share a handler.
func (r *routeRow) settle() {
	slices.SortStableFunc(r.Actions, func(a, b routeAction) int { return compareMethods(a.Methods[0], b.Methods[0]) })
	joined := r.Actions[:0]
	for _, a := range r.Actions {
		r.Methods = append(r.Methods, a.Methods[0])
		if n := len(joined); n != 0 && joined[n-1].Handler == a.Handler {
			joined[n-1].Methods = append(joined[n-1].Methods, a.Methods[0])
			continue
		}
		joined = append(joined, a)
	}
	r.Actions, r.Methods = joined, slices.Compact(r.Methods)
}

// path is the address without {$}, which only stops a pattern from matching
// longer ones.
func (r routeRow) path() string { return strings.TrimSuffix(r.Path, "{$}") }

func (r routeRow) accepts(method string) bool {
	return slices.Contains(r.Methods, method) || slices.Contains(r.Methods, "Any")
}

// opens reports whether a link can reach the route on this host.
func (r routeRow) opens() bool {
	return r.accepts(http.MethodGet) && strings.HasPrefix(r.Path, "/") && !strings.HasPrefix(r.Path, "//")
}

// nearRows finds the routes a developer most likely meant. They must have
// the same number of segments, so the full list still matters. A route for
// another method must match the path exactly.
func nearRows(rows []routeRow, path, method string) []routeRow {
	type match struct {
		row      routeRow
		distance int
	}
	var found []match
	want := strings.Split(strings.Trim(path, "/"), "/")
	for _, row := range rows {
		have := strings.Split(strings.Trim(row.path(), "/"), "/")
		if len(have) != len(want) || strings.Contains(row.Path, "...") || !strings.HasPrefix(row.Path, "/") {
			continue
		}
		distance, ok := segmentDistance(have, want)
		if !ok || distance != 0 && !row.accepts(method) {
			continue
		}
		row.Link = ""
		if row.opens() {
			row.Link = filledPath(row.path(), want)
		}
		found = append(found, match{row, distance})
	}
	slices.SortStableFunc(found, func(a, b match) int { return cmp.Compare(a.distance, b.distance) })
	if len(found) == 0 {
		return longerRows(rows, want, method)
	}
	near := make([]routeRow, 0, 3)
	for _, m := range found[:min(len(found), cap(near))] {
		near = append(near, m.row)
	}
	return near
}

// maxCompared is the longest segment to check for typos. The work grows with
// the square of the length.
const maxCompared = 64

func segmentDistance(have, want []string) (int, bool) {
	total := 0
	for i, segment := range have {
		// A segment such as @{message} takes any value after its prefix.
		if prefix, _, wildcard := strings.Cut(segment, "{"); wildcard {
			if len(want[i]) <= len(prefix) || !strings.HasPrefix(want[i], prefix) {
				return 0, false
			}
			continue
		}
		literal, sent := plainSegment(segment), plainSegment(want[i])
		if literal == sent {
			continue
		}
		long, short := utf8.RuneCountInString(literal), utf8.RuneCountInString(sent)
		if long < short {
			long, short = short, long
		}
		if long > maxCompared || (long-short)*3 > long {
			return 0, false
		}
		distance := editDistance(strings.ToLower(literal), strings.ToLower(sent))
		if distance*3 > long {
			return 0, false
		}
		total += max(distance, 1)
	}
	return total, true
}

// plainSegment decodes one segment, as ServeMux does for both the pattern and
// the request.
func plainSegment(segment string) string {
	if plain, err := url.PathUnescape(segment); err == nil {
		return plain
	}
	return segment
}

// hiddenValues finds path values that a similar route calls private, such as
// {token}. No route matched, so nothing else gives them a name.
func hiddenValues(d deverror.Detail, path string) map[string]bool {
	hidden := map[string]bool{}
	want := strings.Split(strings.Trim(path, "/"), "/")
	literals := map[string]bool{}
	for _, row := range routeRows(d.Routes) {
		_, tail, _ := strings.Cut(row.path(), "/") // Drop a host.
		have := strings.Split(strings.Trim(tail, "/"), "/")
		for _, segment := range have {
			literals[plainSegment(segment)] = true
		}
		for _, value := range privateValues(have, want, strings.HasSuffix(tail, "/")) {
			hidden[plainSegment(value)] = true
		}
	}
	if d.MoreRoutes {
		// A route missing from the list might call any other value private.
		for _, value := range want {
			if plain := plainSegment(value); plain != "" && !literals[plain] {
				hidden[plain] = true
			}
		}
	}
	return hidden
}

// privateValues returns the sent values behind a pattern's private wildcards
// if the address is close to it. A subtree also takes longer addresses.
func privateValues(have, want []string, subtree bool) []string {
	last := len(have) - 1
	rest := strings.HasSuffix(have[last], "...}")
	if len(want) < len(have) || len(want) > len(have) && !rest && !subtree {
		return nil
	}
	sent := slices.Clone(want[:len(have)])
	for i, value := range sent {
		if utf8.RuneCountInString(value) > maxCompared && !strings.Contains(have[i], "{") {
			sent[i] = have[i] // Too long to compare, so assume a typo.
		}
	}
	if _, ok := segmentDistance(have, sent); !ok {
		return nil
	}
	var out []string
	for i, segment := range have {
		if _, name, wildcard := strings.Cut(segment, "{"); !wildcard || !private(strings.TrimSuffix(name, "...}")) {
			continue
		}
		out = append(out, want[i])
		if i == last && rest {
			out = append(out, want[i:]...)
			out = append(out, strings.Join(want[i:], "/"))
		}
	}
	return out
}

// filledPath links to a route with the values that were sent. It returns
// nothing if one is hidden or a browser would read it as part of the path.
func filledPath(path string, want []string) string {
	parts := strings.Split(strings.Trim(path, "/"), "/")
	for i, segment := range parts {
		if !strings.Contains(segment, "{") {
			parts[i] = url.PathEscape(plainSegment(segment))
			if parts[i] == "." || parts[i] == ".." {
				return ""
			}
			continue
		}
		plain := plainSegment(want[i])
		if plain == "." || plain == ".." || !strings.HasPrefix(segment, "{") || private(segment) || hidesValue(want[i]) {
			return ""
		}
		parts[i] = url.PathEscape(plain)
	}
	link := "/" + strings.Join(parts, "/")
	if link != "/" && strings.HasSuffix(path, "/") {
		link += "/"
	}
	return link
}

// editDistance counts the letters to add, remove, replace or swap with the
// next one.
func editDistance(a, b string) int {
	x, y := []rune(a), []rune(b)
	rows := make([][]int, len(x)+1)
	for i := range rows {
		rows[i] = make([]int, len(y)+1)
		for j := range rows[i] {
			if i == 0 || j == 0 {
				rows[i][j] = i + j
				continue
			}
			cost := 1
			if x[i-1] == y[j-1] {
				cost = 0
			}
			rows[i][j] = min(rows[i-1][j]+1, rows[i][j-1]+1, rows[i-1][j-1]+cost)
			if i > 1 && j > 1 && x[i-1] == y[j-2] && x[i-2] == y[j-1] {
				rows[i][j] = min(rows[i][j], rows[i-2][j-2]+1)
			}
		}
	}
	return rows[len(x)][len(y)]
}
