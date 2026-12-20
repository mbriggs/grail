package preview

import (
	"context"
	"fmt"
	"html/template"
	"log/slog"
	"net"
	"net/http"
	"time"

	"github.com/mbriggs/grail/mailer"
)

var list = template.Must(template.New("mail").Parse(`<!doctype html>
<html lang="en">
<meta charset="utf-8">
<meta name="viewport" content="width=device-width, initial-scale=1">
<title>Mail previews</title>
<style>
  :root { color-scheme: light dark; font: 100%/1.5 system-ui, sans-serif }
  body { margin: 0 auto; max-width: 48rem; padding: 2rem 5%; color: light-dark(#093b2d,#fcf9ed); background: light-dark(#fcf9ed,#093b2d) }
  h1 { font: bold 2rem Optima, serif }
  h2 { flex: 1 1 14rem; font-size: 1rem; margin: 0; overflow-wrap: anywhere }
  ul { list-style: none; padding: 0 }
  li { border-top: 1px solid light-dark(#ccd5c8,#467061); padding: .8rem 0; display: flex; flex-wrap: wrap; align-items: center; justify-content: space-between; column-gap: 1rem }
  div { display: flex; flex-wrap: wrap; column-gap: 1.25rem }
  a { color: light-dark(#76500c,#f1c25d); display: grid; align-items: center; min-height: 44px; text-underline-offset: .25em }
  a:focus-visible { outline: 2px solid; outline-offset: 2px }
</style>
<main><h1>Mail previews</h1>
<ul>{{range $name, $parts := .}}
<li><h2>{{$name}}</h2><div>
{{if $parts.Broken}}Preview unavailable. Check the server log and refresh.{{end}}
{{if $parts.HTML}}<a href="?message={{$name}}&amp;part=text/html" aria-label="HTML for {{$name}}">HTML</a>{{end}}
{{if $parts.Text}}<a href="?message={{$name}}&amp;part=text/plain" aria-label="Plain text for {{$name}}">Plain text</a>{{end}}
{{if $parts.Headers}}<a href="?message={{$name}}&amp;part=headers" aria-label="Headers for {{$name}}">Headers</a>{{end}}
</div></li>{{else}}<li>No sample messages.</li>{{end}}</ul></main>
</html>`))

// Index prepares a fixed snapshot of named synthetic messages.
// Mount it on a single development-only path. Labels are independent of headers.
func Index(messages map[string]mailer.Message) (http.Handler, error) {
	result := make(index, len(messages))
	for name, m := range messages {
		if name == "" {
			return nil, fmt.Errorf("preview: missing message name")
		}
		b, err := build(m)
		if err != nil {
			return nil, fmt.Errorf("preview %q: %w", name, err)
		}
		result[name] = func() (*body, error) { return b, nil }
	}
	return result, nil
}

// Catalog renders synthetic messages on request. Loaders can read templates
// from disk. They must be safe to call concurrently and must never send mail.
type Catalog map[string]func() (mailer.Message, error)

// Handler lists available parts by loading each example on a visit to the
// index. Opening a part reloads only that message. Failed loads are logged
// and retried on refresh without affecting other messages.
func (c Catalog) Handler() (http.Handler, error) {
	result := make(index, len(c))
	for name, load := range c {
		if name == "" || load == nil {
			return nil, fmt.Errorf("preview: missing name or loader for %q", name)
		}
		result[name] = func() (*body, error) {
			m, err := load()
			if err != nil {
				return nil, err
			}
			return build(m)
		}
	}
	return result, nil
}

type index map[string]func() (*body, error)

func (i index) load(name string) *body {
	b, err := i[name]()
	if err != nil {
		slog.Error("Mail preview failed", "preview", name, "error", err)
		return nil
	}
	return b
}

func (i index) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	if !prepare(w, r) {
		return
	}
	if name := r.URL.Query().Get("message"); name != "" {
		if i[name] == nil {
			http.NotFound(w, r)
			return
		}
		b := i.load(name)
		if b == nil {
			http.Error(w, "Preview unavailable. Check the server log and refresh.", http.StatusInternalServerError)
			return
		}
		b.render(w, r)
		return
	}
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	if r.Method == http.MethodHead {
		return
	}
	type parts struct{ HTML, Text, Headers, Broken bool }
	links := make(map[string]parts, len(i))
	for name := range i {
		if b := i.load(name); b != nil {
			links[name] = parts{HTML: b.doc != nil, Text: b.text != "" || b.doc == nil, Headers: b.headers != ""}
		} else {
			links[name] = parts{Broken: true}
		}
	}
	_ = list.Execute(w, links)
}

// Serve runs a standalone development server for synthetic messages.
// It prints a loopback URL with a free port and blocks until stopped.
func Serve(messages map[string]mailer.Message) error {
	return serve(Index(messages))
}

// Serve runs a reloadable development server on a loopback address.
func (c Catalog) Serve() error {
	return serve(c.Handler())
}

func serve(index http.Handler, err error) error {
	if err != nil {
		return err
	}
	mux := http.NewServeMux()
	mux.Handle("GET /{$}", index)
	listener, err := (&net.ListenConfig{}).Listen(context.Background(), "tcp", "127.0.0.1:0")
	if err != nil {
		return err
	}
	slog.Info(fmt.Sprintf("Mail previews at http://%s/", listener.Addr()))
	server := http.Server{Handler: mux, ReadHeaderTimeout: 5 * time.Second, IdleTimeout: time.Minute}
	return server.Serve(listener)
}
