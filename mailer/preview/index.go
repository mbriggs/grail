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
<meta charset="utf-8"><title>Mail previews</title>
<h1>Mail previews</h1>
<ul>{{range $name, $parts := .}}
<li>{{$name}}
{{if $parts.Broken}}Preview unavailable. Check the server log and refresh.{{end}}
{{if $parts.HTML}}<a href="?message={{$name}}&amp;part=text/html">HTML</a>{{end}}
{{if $parts.Text}}<a href="?message={{$name}}&amp;part=text/plain">Plain text</a>{{end}}
{{if $parts.Headers}}<a href="?message={{$name}}&amp;part=headers">Headers</a>{{end}}
</li>{{end}}</ul>`))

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
