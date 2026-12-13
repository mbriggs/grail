package web

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"log/slog"
	"mime"
	"net"
	"net/http"
	"strconv"
	"strings"
	"time"
)

// Serve listens on server.Addr. Cancellation stops accepting requests,
// allows ten seconds for active handlers to finish, then closes connections.
// With no read timeout, the default header and idle timeouts are five and
// sixty seconds. Negative values explicitly disable the respective timeout.
// The application owns signals and long-lived hijacked connections.
func Serve(ctx context.Context, server *http.Server) error {
	return ServeWithShutdown(ctx, server, nil)
}

// ServeWithShutdown drains application-owned connections alongside HTTP
// requests. Both share the same deadline. The hook must honor cancellation.
func ServeWithShutdown(ctx context.Context, server *http.Server, shutdown func(context.Context) error) error {
	ln, err := new(net.ListenConfig).Listen(ctx, "tcp", server.Addr)
	if err != nil {
		return err
	}
	slog.Info("listening", "addr", ln.Addr().String())
	return serve(ctx, server, ln, shutdown)
}

func serve(ctx context.Context, server *http.Server, ln net.Listener, shutdown func(context.Context) error) error {
	// Preserve net/http's positive ReadTimeout fallback for both settings.
	if server.ReadTimeout <= 0 {
		if server.ReadHeaderTimeout == 0 {
			server.ReadHeaderTimeout = 5 * time.Second
		}
		if server.IdleTimeout == 0 {
			server.IdleTimeout = time.Minute
		}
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
	drain, cancel := context.WithTimeout(context.Background(), 10*time.Second)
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

// Health reports process liveness without querying external dependencies.
func Health(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "no-store")
	w.Header().Add("Vary", "Accept")
	if strings.HasSuffix(r.URL.Path, ".json") || prefersHealthJSON(r.Header.Get("Accept")) {
		w.Header().Set("Content-Type", "application/json")
		json.NewEncoder(w).Encode(map[string]string{"status": "up", "timestamp": time.Now().UTC().Format(time.RFC3339)})
		return
	}
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	io.WriteString(w, `<!doctype html><html><body style="background-color: green"></body></html>`)
}

// Use HTML for wildcards and break equal preferences in request order.
func prefersHealthJSON(accept string) bool {
	var best float64
	var json bool
	for part := range strings.SplitSeq(accept, ",") {
		typ, params, err := mime.ParseMediaType(part)
		if err != nil || (typ != "application/json" && typ != "text/html" && typ != "*/*") {
			continue
		}
		q := 1.0
		if raw, ok := params["q"]; ok {
			q, err = strconv.ParseFloat(raw, 64)
			if err != nil || q > 1 {
				continue
			}
		}
		if q > best {
			best, json = q, typ == "application/json"
		}
	}
	return json
}
