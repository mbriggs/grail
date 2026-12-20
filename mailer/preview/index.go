package preview

import (
	"context"
	"fmt"
	"html/template"
	"log"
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
{{if $parts.HTML}}<a href="?message={{$name}}&amp;part=text/html">HTML</a>{{end}}
{{if $parts.Text}}<a href="?message={{$name}}&amp;part=text/plain">Plain text</a>{{end}}
</li>{{end}}</ul>`))

// Index lists named synthetic messages and serves their bodies through New.
// Mount it on a single development-only path. Labels are independent of headers.
func Index(messages map[string]mailer.Message) (http.Handler, error) {
	type parts struct{ HTML, Text bool }
	links := make(map[string]parts)
	bodies := make(map[string]http.Handler)
	for name, m := range messages {
		if name == "" {
			return nil, fmt.Errorf("preview: missing message name")
		}
		h, err := New(m)
		if err != nil {
			return nil, fmt.Errorf("preview %q: %w", name, err)
		}
		links[name] = parts{m.HTML != "", m.Body != "" || m.HTML == ""}
		bodies[name] = h
	}
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if name := r.URL.Query().Get("message"); name != "" {
			if h := bodies[name]; h != nil {
				h.ServeHTTP(w, r)
			} else {
				http.NotFound(w, r)
			}
			return
		}
		if !prepare(w, r) {
			return
		}
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		if r.Method != http.MethodHead {
			_ = list.Execute(w, links)
		}
	}), nil
}

// Serve runs a standalone development server for synthetic messages.
// It prints a loopback URL with a free port and blocks until stopped.
func Serve(messages map[string]mailer.Message) error {
	index, err := Index(messages)
	if err != nil {
		return err
	}
	mux := http.NewServeMux()
	mux.Handle("GET /{$}", index)
	listener, err := (&net.ListenConfig{}).Listen(context.Background(), "tcp", "127.0.0.1:0")
	if err != nil {
		return err
	}
	log.Printf("Mail previews at http://%s/", listener.Addr())
	server := http.Server{Handler: mux, ReadHeaderTimeout: 5 * time.Second, IdleTimeout: time.Minute}
	return server.Serve(listener)
}
