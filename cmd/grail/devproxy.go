package main

import (
	"bytes"
	"cmp"
	"context"
	"crypto/rand"
	_ "embed"
	"fmt"
	"html/template"
	"io"
	"log/slog"
	"maps"
	"mime"
	"net"
	"net/http"
	"net/http/httputil"
	"net/netip"
	"path"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/mbriggs/grail/internal/deverror"
)

// A navigation waits this long before showing progress. Other requests
// cannot use a status page, so they wait for the build or the longer limit.
const (
	quickBuild = time.Second
	slowBuild  = 2 * time.Minute
)

// The status page sends the last build it knows about in this header and
// gets an empty response once a later one finishes.
const buildHeader = "Grail-Dev-Build"

// attempt is the outcome for one version of the source files. Read app and
// failure only after done closes. A failed build has no app.
type attempt struct {
	app     http.Handler
	tree    sourceTree
	done    chan struct{}
	failure string
	id      int64
}

func (a *attempt) settled() bool {
	select {
	case <-a.done:
		return true
	default:
		return false
	}
}

// devGate holds each request until the files present when it arrived have
// been built. A build answers requests for its files and for earlier edits.
// Requests for later edits keep waiting, so a form held by a failed build is
// never sent to the repair.
type devGate struct {
	source   appSource
	sources  func() (sourceTree, error)
	current  *attempt   // The latest version seen.
	pending  []*attempt // Unsettled versions, oldest first.
	last     *attempt   // The latest outcome. Nil after its app stops.
	scanned  time.Time
	progress time.Duration
	mu       sync.Mutex
}

func newDevGate(sources func() (sourceTree, error)) *devGate {
	g := &devGate{sources: sources, progress: quickBuild}
	// Pages left open across a restart must not outrank new builds.
	g.current = &attempt{done: make(chan struct{}), id: time.Now().UnixMilli()}
	g.pending = []*attempt{g.current}
	return g
}

// scan serializes every read of the tree, so an older reading can never
// replace a newer one.
func (g *devGate) scan() (sourceTree, error) {
	g.mu.Lock()
	defer g.mu.Unlock()
	return g.scanLocked()
}

func (g *devGate) scanLocked() (sourceTree, error) {
	start := time.Now()
	tree, err := g.sources()
	if err != nil {
		return nil, err
	}
	g.scanned = start
	if maps.Equal(tree, g.current.tree) {
		return tree, nil
	}
	g.advance(tree)
	if g.last != nil && maps.Equal(tree, g.last.tree) {
		// The edit was undone, so no build will follow.
		g.finish(len(g.pending), g.last.app, g.last.failure)
	}
	return tree, nil
}

func (g *devGate) advance(tree sourceTree) {
	g.current = &attempt{tree: tree, done: make(chan struct{}), id: g.current.id + 1}
	g.pending = append(g.pending, g.current)
}

// admit returns the attempt that covers all edits made before the call.
// Requests that arrive together share one scan.
func (g *devGate) admit() *attempt {
	arrived := time.Now()
	g.mu.Lock()
	defer g.mu.Unlock()
	if g.scanned.Before(arrived) {
		if _, err := g.scanLocked(); err != nil {
			// The watcher reports a persistent error in the terminal.
			return g.current
		}
	}
	return g.current
}

// settle publishes the outcome for tree, which scan must have returned.
func (g *devGate) settle(tree sourceTree, app http.Handler, failure string) {
	g.mu.Lock()
	defer g.mu.Unlock()
	if g.current.settled() && maps.Equal(tree, g.current.tree) {
		// A slow app started after its failure was reported.
		g.advance(tree)
	}
	covered := 0
	for i, a := range g.pending {
		if maps.Equal(tree, a.tree) {
			covered = i + 1
		}
	}
	g.last = &attempt{tree: tree, app: app, failure: failure}
	g.finish(covered, app, failure)
}

// finish answers the oldest n pending attempts.
func (g *devGate) finish(n int, app http.Handler, failure string) {
	for _, a := range g.pending[:n] {
		a.app, a.failure = app, failure
		close(a.done)
	}
	g.pending = slices.Clone(g.pending[n:])
}

// retire forgets the running app before it stops. New requests wait for its
// replacement, even if both have the same files.
func (g *devGate) retire() {
	g.mu.Lock()
	defer g.mu.Unlock()
	g.last = nil
	if g.current.settled() {
		g.advance(g.current.tree)
	}
}

// retireApp holds new requests once a running process has stopped, until the
// server knows why. It leaves a newer build failure in place.
func (g *devGate) retireApp() {
	g.mu.Lock()
	running := g.last != nil && g.last.app != nil
	g.mu.Unlock()
	if running {
		g.retire()
	}
}

func (g *devGate) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	if after := r.Header.Get(buildHeader); after != "" {
		g.awaitBuild(w, r, after)
		return
	}
	a := g.admit()
	limit := slowBuild
	navigation := r.Method == http.MethodGet && r.Header.Get("Sec-Fetch-Mode") == "navigate"
	if navigation {
		limit = g.progress
	}
	timer := time.NewTimer(limit)
	defer timer.Stop()
	select {
	case <-a.done:
	case <-r.Context().Done():
		return
	case <-timer.C:
		writeStatus(w, r, buildStatus{Title: "Rebuilding", After: a.id - 1})
		return
	}
	if a.app == nil {
		status := failureStatus(a.failure)
		if localRequest(r) {
			g.source.explain(&status)
		} else {
			// Another device learns only which of the two happened.
			title := "Build failed"
			if status.Stopped != "" {
				title, status.Stopped = "App stopped", "app"
			}
			status = buildStatus{Title: title, Stopped: status.Stopped}
		}
		status.After = a.id
		writeStatus(w, r, status)
		return
	}
	a.app.ServeHTTP(w, r)
}

// awaitBuild answers when a build after the given one finishes. The page
// asks again after a timeout, so a sleeping laptop recovers.
func (g *devGate) awaitBuild(w http.ResponseWriter, r *http.Request, after string) {
	w.Header().Set("Cache-Control", "no-store")
	id, err := strconv.ParseInt(after, 10, 64)
	if err != nil {
		http.Error(w, "Invalid build.", http.StatusBadRequest)
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), 25*time.Second)
	defer cancel()
	tick := time.NewTicker(100 * time.Millisecond)
	defer tick.Stop()
	for {
		g.mu.Lock()
		a := g.current
		g.mu.Unlock()
		if a.id > id && a.settled() {
			w.WriteHeader(http.StatusNoContent)
			return
		}
		select {
		case <-ctx.Done():
			w.WriteHeader(http.StatusAccepted)
			return
		case <-tick.C:
		}
	}
}

type buildStatus struct {
	Title, Detail, Nonce    string
	Stack, Route, RequestID string
	After                   int64
	Unsent, Reload          bool
	Stopped                 string // The app or worker that exited. Only an edit starts it again.
	Failed, Repeat          bool   // The app ran. Repeat warns that it may have saved.
	Issues                  []issue
	Frames, AppFrames       []frame
	Request                 *requestInfo
	Miss                    *routeMiss    // Set when no route took the request.
	Help                    string        // How to fix a form that Grail refused.
	Form                    string        // The page that sent the form, if a link can open it.
	Causes                  []reportCause // Set when an error holds others or can be checked for.
	MoreCauses              bool
	Markdown, JSON          string
	Returned                *frame // The function that returned the error to Grail.
	More                    bool   // The build reported errors beyond Issues.
}

// Multiline reports whether the detail says more than the headline.
func (b *buildStatus) Multiline() bool { return strings.Contains(strings.TrimSpace(b.Detail), "\n") }

// Truncated reports whether the app cut the trace to fit a header.
func (b *buildStatus) Truncated() bool { return strings.HasSuffix(b.Stack, deverror.Truncated) }

// Unlocated reports whether the app returned an error with no known source.
func (b *buildStatus) Unlocated() bool { return b.Title == "Application error" }

// Headline is the error itself, a count when a build reports several, or the
// title when there is no error to show.
func (b *buildStatus) Headline() string {
	switch {
	case len(b.Issues) > 1 && b.More:
		return fmt.Sprintf("More than %d errors", len(b.Issues))
	case len(b.Issues) > 1:
		return fmt.Sprintf("%d errors", len(b.Issues))
	case len(b.Issues) == 1:
		return cmp.Or(b.Issues[0].Message, b.Title)
	}
	first, _, _ := strings.Cut(strings.TrimSpace(b.Detail), "\n")
	return cmp.Or(first, b.Title)
}

// HeadlineSize picks a type size, so a long message leaves room for the code.
func (b *buildStatus) HeadlineSize() string {
	switch h := b.Headline(); {
	case len(h) > 240 || strings.Contains(h, "\n"):
		return "long"
	case len(h) > 60:
		return "mid"
	}
	return ""
}

// Alone reports whether the headline says everything there is to show.
func (b *buildStatus) Alone() bool {
	return len(b.Issues) == 0 && b.Stack == "" && b.Request == nil && b.Miss == nil && len(b.Causes) == 0 && !b.Multiline()
}

//go:embed devproxy.tmpl
var statusSource string

var statusPage = template.Must(template.New("status").Funcs(template.FuncMap{
	"group":  func(name string, fields []field) fieldGroup { return fieldGroup{Name: name, Fields: fields} },
	"base":   path.Base,
	"inc":    func(n int) int { return n + 1 },
	"hidden": hidesValue,
	// Every second part was in backticks.
	"quoted":  func(text string) []string { return strings.Split(text, "`") },
	"odd":     func(n int) bool { return n%2 == 1 },
	"threads": threads,
	// A long path should wrap between directories.
	"breaks": func(path string) []string { return strings.SplitAfter(path, "/") },
}).Parse(statusSource))

type fieldGroup struct {
	Name   string
	Fields []field
}

func writeStatus(w http.ResponseWriter, r *http.Request, s buildStatus) {
	// Reloading the result of a form would ask the browser to resend it.
	s.Reload = r.Method == http.MethodGet
	s.Unsent = !s.Reload && r.Method != http.MethodHead
	h := w.Header()
	s.secure(h)
	var err error
	if acceptsHTML(r) {
		h.Set("Content-Type", "text/html; charset=utf-8")
		w.WriteHeader(http.StatusServiceUnavailable)
		err = statusPage.Execute(w, &s)
	} else {
		h.Set("Content-Type", "text/plain; charset=utf-8")
		w.WriteHeader(http.StatusServiceUnavailable)
		text := s.Title + ". See the terminal running grail server.\n"
		if s.Detail != "" {
			text = s.Title + ".\n\n" + s.Detail + "\n"
		}
		_, err = io.WriteString(w, text)
	}
	if err != nil && r.Context().Err() == nil {
		slog.Error("write build status", "error", err)
	}
}

// secure sets the page's own policy, replacing any the app chose.
func (b *buildStatus) secure(h http.Header) {
	b.Nonce = rand.Text()
	h.Set("Cache-Control", "no-store")
	h.Set("X-Content-Type-Options", "nosniff")
	h.Set("X-Frame-Options", "DENY")
	h.Set("Referrer-Policy", "no-referrer")
	h.Set("Content-Security-Policy", "default-src 'none'; connect-src 'self'; style-src 'nonce-"+b.Nonce+"'; script-src 'nonce-"+b.Nonce+"'; base-uri 'none'; form-action 'none'; frame-ancestors 'none'")
}

// acceptsHTML ignores wildcards, which scripts and command-line clients send.
func acceptsHTML(r *http.Request) bool {
	for item := range strings.SplitSeq(strings.Join(r.Header.Values("Accept"), ","), ",") {
		media, params, err := mime.ParseMediaType(item)
		if err != nil || media != "text/html" {
			continue
		}
		q, err := strconv.ParseFloat(cmp.Or(params["q"], "1"), 64)
		return err == nil && q > 0
	}
	return false
}

// wantsCause limits error pages to whole documents. A Turbo frame needs its
// own element back, and other clients cannot use a page.
func wantsCause(r *http.Request) bool {
	return r.Method != http.MethodHead && r.Header.Get("Turbo-Frame") == "" && acceptsHTML(r) && localRequest(r)
}

func (s appSource) causeOf(resp *http.Response, detail deverror.Detail, missed bool) buildStatus {
	b := buildStatus{
		Title: detail.Title, Detail: detail.Message, Stack: detail.Stack, Route: detail.Route, RequestID: detail.RequestID,
		Failed: true, Repeat: !missed && resp.Request.Method != http.MethodGet && resp.StatusCode != http.StatusServiceUnavailable,
	}
	b.Causes, b.MoreCauses = s.causes(detail), detail.MoreCauses
	switch {
	case detail.Help != "":
		s.explainRefusal(&b, detail, resp)
	case missed && detail.Title == "Routes":
		b.Miss, b.RequestID = s.listRoutes(detail), ""
		b.Miss.Listed = true
		resp.StatusCode, resp.Status = http.StatusOK, "200 OK"
	case missed:
		if b.Request = describeRequest(resp, "", detail); b.Request != nil {
			allow := ""
			if resp.StatusCode == http.StatusMethodNotAllowed {
				allow = resp.Header.Get("Allow")
			}
			b.Title, b.Detail = s.explainMiss(&b, detail, allow)
		}
	default:
		b.Request = describeRequest(resp, detail.Route)
		b.Returned = s.function(detail.ReturnedBy)
	}
	s.explain(&b)
	b.showInHeadline(detail.Causes) // Last, because explain can change the headline.
	return b
}

// unanswered reports whether a request reached no handler, because no route
// took it or because Grail refused its form.
func unanswered(status int, d deverror.Detail) (missed, refused bool) {
	missed = d.Method != "" && (status == http.StatusNotFound || status == http.StatusMethodNotAllowed)
	return missed, d.Help != "" && status == http.StatusForbidden
}

// showCause replaces a failed document with the app's explanation. Every
// response loses the private header, whether or not it is shown.
func (s appSource) showCause(resp *http.Response) error {
	detail, ok := deverror.Take(resp.Header)
	missed, refused := unanswered(resp.StatusCode, detail)
	if !ok || resp.StatusCode < 500 && !missed && !refused || resp.Request.Header.Get(deverror.Token) == "" {
		return nil
	}
	media, _, _ := mime.ParseMediaType(resp.Header.Get("Content-Type"))
	if media != "" && media != "text/html" && media != "text/plain" {
		return nil
	}
	b := s.causeOf(resp, detail, missed)
	b.secure(resp.Header)
	var page bytes.Buffer
	if err := statusPage.Execute(&page, &b); err != nil {
		return err
	}
	if err := resp.Body.Close(); err != nil {
		slog.Warn("close failed response", "error", err)
	}
	for _, name := range []string{"Content-Disposition", "Content-Encoding", "Etag", "Last-Modified", "Trailer"} {
		resp.Header.Del(name)
	}
	resp.Header.Set("Content-Type", "text/html; charset=utf-8")
	resp.Header.Set("Content-Length", strconv.Itoa(page.Len()))
	resp.ContentLength, resp.TransferEncoding, resp.Trailer = int64(page.Len()), nil, nil
	resp.Body = io.NopCloser(&page)
	return nil
}

// Build output quotes source code. Show it only to a browser on this machine
// that asked for a local name. The name check stops a website whose DNS
// points here, and forwarding headers reveal a tunnel.
func localRequest(r *http.Request) bool {
	for _, name := range []string{"Forwarded", "Via", "X-Forwarded-For", "X-Forwarded-Host", "X-Forwarded-Proto", "X-Real-Ip"} {
		if len(r.Header.Values(name)) != 0 {
			return false
		}
	}
	if !peerAddr(r).IsLoopback() {
		return false
	}
	host := r.Host
	if name, _, err := net.SplitHostPort(host); err == nil {
		host = name
	}
	host = strings.ToLower(strings.Trim(host, "[]"))
	if host == "localhost" || strings.HasSuffix(host, ".localhost") {
		return true
	}
	ip, err := netip.ParseAddr(host)
	return err == nil && ip.IsLoopback()
}

func peerAddr(r *http.Request) netip.Addr {
	addr, _ := netip.ParseAddrPort(r.RemoteAddr)
	return addr.Addr().Unmap()
}

// proxyTrust records which upstream proxies the developer trusts. The app
// must also trust this process, which reports the browser's address to it.
type proxyTrust struct {
	source   appSource
	token    string // Lets the app recognize this process.
	env      string
	prefixes []netip.Prefix
}

func newProxyTrust(cidrs string) (proxyTrust, error) {
	const local = "127.0.0.1/32,::1/128"
	if strings.TrimSpace(cidrs) == "" {
		return proxyTrust{env: local, token: rand.Text()}, nil
	}
	trust := proxyTrust{env: cidrs + "," + local, token: rand.Text()}
	for raw := range strings.SplitSeq(cidrs, ",") {
		p, err := netip.ParsePrefix(strings.TrimSpace(raw))
		if err != nil {
			return proxyTrust{}, fmt.Errorf("GRAIL_TRUSTED_PROXIES: %w", err)
		}
		trust.prefixes = append(trust.prefixes, p)
	}
	return trust, nil
}

func (t proxyTrust) contains(ip netip.Addr) bool {
	for _, p := range t.prefixes {
		if p.Contains(ip) {
			return true
		}
	}
	return false
}

// rewrite preserves the browser's Host and exact query. A trusted upstream
// keeps its forwarding headers. Anyone else's are replaced.
func (t proxyTrust) rewrite(addr string) func(*httputil.ProxyRequest) {
	return func(p *httputil.ProxyRequest) {
		p.Out.URL.Scheme, p.Out.URL.Host = "http", addr
		p.Out.URL.RawQuery = p.In.URL.RawQuery
		p.Out.Host = p.In.Host
		for _, name := range []string{"Forwarded", "X-Forwarded-Host"} {
			if v := p.In.Header.Values(name); len(v) != 0 {
				p.Out.Header[name] = v
			}
		}
		p.Out.Header.Del(deverror.Token)
		if wantsCause(p.In) {
			p.Out.Header.Set(deverror.Token, t.token)
			p.Out = remember(p.In, p.Out)
		}
		peer := peerAddr(p.In)
		if !t.contains(peer) {
			p.Out.Header.Set("X-Forwarded-Proto", "http")
			p.Out.Header.Set("X-Forwarded-For", peer.String())
			return
		}
		if proto := p.In.Header.Values("X-Forwarded-Proto"); len(proto) != 0 {
			p.Out.Header["X-Forwarded-Proto"] = proto
		}
		// Without a client address, let the app reject the upstream's request.
		if chain := p.In.Header.Values("X-Forwarded-For"); len(chain) != 0 {
			p.Out.Header.Set("X-Forwarded-For", strings.Join(chain, ", ")+", "+peer.String())
		}
	}
}

// app forwards to one running build. A fresh connection per request means
// a write is never replayed after an idle connection closes.
func (t proxyTrust) app(addr string) http.Handler {
	return &httputil.ReverseProxy{
		Rewrite:        t.rewrite(addr),
		Transport:      &http.Transport{DisableKeepAlives: true, DisableCompression: true},
		FlushInterval:  -1,
		ModifyResponse: t.source.showCause,
		ErrorHandler: func(w http.ResponseWriter, r *http.Request, err error) {
			if r.Context().Err() != nil {
				return
			}
			slog.Error("app closed the request", "error", err)
			http.Error(w, "The app stopped before answering. See the terminal running grail server.", http.StatusBadGateway)
		},
	}
}
