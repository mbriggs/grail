package web

import (
	"cmp"
	"context"
	"errors"
	"io"
	"log/slog"
	"net"
	"net/http"
	"os"
	"strings"
	"time"
)

// Serve listens on server.Addr. An empty address uses GRAIL_ADDR,
// defaulting to 127.0.0.1:3000. Cancellation stops accepting requests,
// allows ten seconds for active handlers to finish, then closes connections.
// Default header, read/write, and idle timeouts are five, thirty, and sixty
// seconds. Negative values explicitly disable the respective timeout.
// The application owns signals and long-lived hijacked connections.
func Serve(ctx context.Context, server *http.Server) error {
	return ServeWithShutdown(ctx, server, nil)
}

func listenAddress(addr string) string {
	return cmp.Or(addr, os.Getenv("GRAIL_ADDR"), "127.0.0.1:3000")
}

// ServeWithShutdown listens like Serve and drains application-owned connections alongside HTTP
// requests. Both share the same deadline. The hook must honor cancellation.
func ServeWithShutdown(ctx context.Context, server *http.Server, shutdown func(context.Context) error) error {
	ln, err := new(net.ListenConfig).Listen(ctx, "tcp", listenAddress(server.Addr))
	if err != nil {
		return err
	}
	slog.Info("listening", "addr", ln.Addr().String())
	return serve(ctx, server, ln, shutdown)
}

func serve(ctx context.Context, server *http.Server, ln net.Listener, shutdown func(context.Context) error) error {
	if server.ReadHeaderTimeout == 0 {
		server.ReadHeaderTimeout = 5 * time.Second
	}
	if server.ReadTimeout == 0 {
		server.ReadTimeout = 30 * time.Second
	}
	if server.WriteTimeout == 0 {
		server.WriteTimeout = 30 * time.Second
	}
	if server.IdleTimeout == 0 {
		server.IdleTimeout = time.Minute
	}
	done := make(chan error, 1)
	go func() { done <- server.Serve(ln) }()
	select {
	case err := <-done:
		if errors.Is(err, http.ErrServerClosed) {
			return nil
		}
		return err
	case <-ctx.Done():
	}
	drain, cancel := context.WithTimeout(context.WithoutCancel(ctx), 10*time.Second)
	defer cancel()
	var extra chan error
	if shutdown != nil {
		extra = make(chan error, 1)
		go func() { extra <- shutdown(drain) }()
	}
	err := server.Shutdown(drain)
	if err != nil {
		err = errors.Join(err, server.Close())
	}
	if stopped := <-done; !errors.Is(stopped, http.ErrServerClosed) {
		err = errors.Join(err, stopped)
	}
	if extra != nil {
		err = errors.Join(err, <-extra)
	}
	return err
}

// WithHealth serves GET and HEAD on /up and /up.json before next.
// Wrap the proxy handler when local probes omit forwarded headers.
func WithHealth(next http.Handler) http.Handler {
	mux := http.NewServeMux()
	mux.HandleFunc("GET /up", Health)
	mux.HandleFunc("GET /up.json", Health)
	mux.Handle("/", next)
	return mux
}

// Health reports process liveness without querying external dependencies.
func Health(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "no-store")
	asJSON := strings.HasSuffix(r.URL.Path, ".json")
	if !asJSON {
		vary(w.Header(), "Accept")
		asJSON = Negotiate(r, HTML, JSON) == JSON
	}
	var err error
	if asJSON {
		err = RenderJSON(map[string]string{
			"status":    "up",
			"timestamp": time.Now().UTC().Format(time.RFC3339),
		}, http.StatusOK)(w)
	} else {
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		_, err = io.WriteString(w, `<!doctype html><html><body style="background-color: green"></body></html>`)
	}
	if err != nil {
		reportRequest(r, nil, err)
	}
}
