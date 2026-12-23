package web

import (
	"errors"
	"net/http"
	"path"
	"regexp"
	"slices"
	"strings"
)

// ScriptPolicy restricts page scripts to trusted directories. The zero
// value blocks scripts and workers. Other resource types such as styles,
// images and connections remain unrestricted.
type ScriptPolicy struct {
	// Importmap admits its own inline map and no other inline content.
	Importmap *Importmap
	// Worker is the exact root-relative path of a worker script.
	Worker string
	// Scripts contains root-relative or absolute HTTPS directories ending
	// in a slash. Serve only trusted code at these paths.
	Scripts []string
}

// Host is request input. In particular, a wildcard, directive separator
// or scheme must never become part of a source expression.
var scriptHost = regexp.MustCompile(`^[a-zA-Z0-9-]+(\.[a-zA-Z0-9-]+)*\.?(:[0-9]+)?$`)
var scriptPath = regexp.MustCompile(`^/[a-zA-Z0-9_./~-]+$`)

func validScriptSource(source string, directory bool) bool {
	if rest, ok := strings.CutPrefix(source, "https://"); ok {
		host, suffix, found := strings.Cut(rest, "/")
		if !directory || !found || !scriptHost.MatchString(host) {
			return false
		}
		source = "/" + suffix
	}
	if strings.HasSuffix(source, "/") != directory {
		return false
	}
	name := strings.TrimSuffix(source, "/")
	return scriptPath.MatchString(name) && path.Clean(name) == name
}

// Handler validates configured paths at setup and panics on invalid ones.
// Mount it on page handlers. A response can set a more specific policy,
// as storage.ServeDownload does for an attachment.
func (p ScriptPolicy) Handler(next http.Handler) http.Handler {
	h, err := p.handler(next)
	if err != nil {
		panic(err.Error())
	}
	return h
}

func (p ScriptPolicy) handler(next http.Handler) (http.Handler, error) {
	p.Scripts = slices.Clone(p.Scripts)
	for _, dir := range p.Scripts {
		if !validScriptSource(dir, true) {
			return nil, errors.New("web: invalid script directory")
		}
	}
	if p.Importmap != nil && p.Importmap.source == "" {
		return nil, errors.New("web: build the import map with NewImportmap")
	}
	if p.Worker != "" && !validScriptSource(p.Worker, false) {
		return nil, errors.New("web: invalid worker path")
	}
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Security-Policy", framePolicy+p.header(r.Host))
		next.ServeHTTP(w, r)
	}), nil
}

func (p ScriptPolicy) header(host string) string {
	const base = "object-src 'none'; base-uri 'self'; script-src "
	if !scriptHost.MatchString(host) {
		return base + "'none'; worker-src 'none'"
	}
	scripts := make([]string, 0, len(p.Scripts))
	for _, dir := range p.Scripts {
		if strings.HasPrefix(dir, "/") {
			dir = host + dir
		}
		scripts = append(scripts, dir)
	}
	if p.Importmap != nil {
		scripts = append(scripts, p.Importmap.hash())
	}
	if len(scripts) == 0 {
		scripts = append(scripts, "'none'")
	}
	worker := "'none'"
	if p.Worker != "" {
		worker = host + p.Worker
	}
	return base + strings.Join(scripts, " ") + "; worker-src " + worker
}
