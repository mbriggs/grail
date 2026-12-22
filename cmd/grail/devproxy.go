package main

import (
	"context"
	"crypto/rand"
	_ "embed"
	"fmt"
	"html/template"
	"io"
	"log/slog"
	"maps"
	"net"
	"net/http"
	"net/http/httputil"
	"net/netip"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"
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
		status := buildStatus{Title: "Build failed", After: a.id}
		if localRequest(r) {
			status.Detail = a.failure
		}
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
	Title, Detail, Nonce string
	After                int64
	Unsent, Reload       bool
}

//go:embed devproxy.tmpl
var statusSource string

var statusPage = template.Must(template.New("status").Parse(statusSource))

func writeStatus(w http.ResponseWriter, r *http.Request, s buildStatus) {
	// Reloading the result of a form would ask the browser to resend it.
	s.Reload = r.Method == http.MethodGet
	s.Unsent = !s.Reload && r.Method != http.MethodHead
	s.Nonce = rand.Text()
	h := w.Header()
	h.Set("Cache-Control", "no-store")
	h.Set("X-Content-Type-Options", "nosniff")
	h.Set("X-Frame-Options", "DENY")
	h.Set("Referrer-Policy", "no-referrer")
	h.Set("Content-Security-Policy", "default-src 'none'; connect-src 'self'; style-src 'nonce-"+s.Nonce+"'; script-src 'nonce-"+s.Nonce+"'; base-uri 'none'; form-action 'none'; frame-ancestors 'none'")
	var err error
	if strings.Contains(r.Header.Get("Accept"), "text/html") {
		h.Set("Content-Type", "text/html; charset=utf-8")
		w.WriteHeader(http.StatusServiceUnavailable)
		err = statusPage.Execute(w, s)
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
	env      string
	prefixes []netip.Prefix
}

func newProxyTrust(cidrs string) (proxyTrust, error) {
	const local = "127.0.0.1/32,::1/128"
	if strings.TrimSpace(cidrs) == "" {
		return proxyTrust{env: local}, nil
	}
	trust := proxyTrust{env: cidrs + "," + local}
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
		Rewrite:       t.rewrite(addr),
		Transport:     &http.Transport{DisableKeepAlives: true, DisableCompression: true},
		FlushInterval: -1,
		ErrorHandler: func(w http.ResponseWriter, r *http.Request, err error) {
			if r.Context().Err() != nil {
				return
			}
			slog.Error("app closed the request", "error", err)
			http.Error(w, "The app stopped before answering. See the terminal running grail server.", http.StatusBadGateway)
		},
	}
}
