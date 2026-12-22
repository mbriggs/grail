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

// Serve listens on server.Addr. An empty address defaults to
// 127.0.0.1:3000. Cancellation stops accepting requests,
// allows ten seconds for active handlers to finish, then closes connections.
// Default header, read/write, and idle timeouts are five, thirty, and sixty
// seconds. Negative values explicitly disable the respective timeout.
// The application owns signals and long-lived hijacked connections.
// Shutdown hooks run concurrently with HTTP shutdown under the same deadline.
// Each hook must honor cancellation.
func Serve(ctx context.Context, server *http.Server, shutdown ...func(context.Context) error) error {
	ln, err := new(net.ListenConfig).Listen(ctx, "tcp", listenAddress(server.Addr))
	if err != nil {
		return err
	}
	if err := announce(ln.Addr().String()); err != nil {
		return errors.Join(err, ln.Close())
	}
	return serve(ctx, server, ln, shutdown...)
}

// grail server owns the public address during development and logs it. It
// names a file for the private address its proxy should use. Rename the
// file into place so the proxy never reads part of an address.
func announce(addr string) error {
	path := os.Getenv("GRAIL_READY_FILE")
	if path == "" {
		slog.Info("listening", "addr", addr)
		return nil
	}
	// #nosec G703 -- The parent development server chooses this private path.
	if err := os.WriteFile(path+".tmp", []byte(addr), 0600); err != nil {
		return err
	}
	return os.Rename(path+".tmp", path) // #nosec G703 -- The same private path.
}

func listenAddress(addr string) string {
	return cmp.Or(addr, "127.0.0.1:3000")
}

func serve(ctx context.Context, server *http.Server, ln net.Listener, shutdown ...func(context.Context) error) error {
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
	extra := make(chan error, len(shutdown))
	for _, hook := range shutdown {
		if hook != nil {
			go func() { extra <- hook(drain) }()
		} else {
			extra <- nil
		}
	}
	err := server.Shutdown(drain)
	if err != nil {
		err = errors.Join(err, server.Close())
	}
	if stopped := <-done; !errors.Is(stopped, http.ErrServerClosed) {
		err = errors.Join(err, stopped)
	}
	for range shutdown {
		err = errors.Join(err, <-extra)
	}
	return err
}

// withHealth serves GET and HEAD on /up and /up.json before next.
// Wrap the proxy handler when local probes omit forwarded headers.
func withHealth(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method == http.MethodGet || r.Method == http.MethodHead {
			switch r.URL.EscapedPath() {
			case "/up", "/up.json":
				health(w, r)
				return
			}
		}
		next.ServeHTTP(w, r)
	})
}

// health reports process liveness without querying external dependencies.
func health(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "no-store")
	asJSON := strings.HasSuffix(r.URL.Path, ".json")
	if !asJSON {
		vary(w.Header(), "Accept")
		asJSON = negotiate(r, HTML, JSON) == JSON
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
