package web

import (
	"cmp"
	"context"
	"errors"
	"io"
	"log/slog"
	"maps"
	"net"
	"net/http"
	"os"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/mbriggs/grail/internal/environment"
)

// Serve listens on server.Addr. An empty address defaults to
// 127.0.0.1:3000. Cancellation stops accepting requests,
// allows ten seconds for active handlers to finish, then closes connections.
// Default header, read/write, and idle timeouts are five, thirty, and sixty
// seconds. Negative values explicitly disable the respective timeout.
// The application owns signals. A handler that hijacks connections, such as a
// WebSocket server, closes them with OnShutdown or a shutdown hook.
// Shutdown hooks run concurrently with HTTP shutdown under the same deadline.
// Each hook must honor cancellation.
func Serve(ctx context.Context, server *http.Server, shutdown ...func(context.Context) error) error {
	ln, err := new(net.ListenConfig).Listen(ctx, "tcp", listenAddress(server.Addr))
	if err != nil {
		return err
	}
	if server.Addr == "" && environment.Protected(os.Getenv("GRAIL_ENV")) && os.Getenv("GRAIL_READY_FILE") == "" {
		slog.Warn(LocalAddressWarning)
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

// LocalAddressWarning says why nothing outside the machine or container gets through.
const LocalAddressWarning = "GRAIL_ADDR isn't set, so the server listens on 127.0.0.1:3000, which only this machine can reach. In a container set GRAIL_ADDR=:3000"

// serverTimeout bounds how long a request takes to arrive, and its response to leave.
const serverTimeout = 30 * time.Second

func serve(ctx context.Context, server *http.Server, ln net.Listener, shutdown ...func(context.Context) error) error {
	if server.ReadHeaderTimeout == 0 {
		server.ReadHeaderTimeout = 5 * time.Second
	}
	if server.ReadTimeout == 0 {
		server.ReadTimeout = serverTimeout
	}
	if server.WriteTimeout == 0 {
		server.WriteTimeout = serverTimeout
	}
	if server.IdleTimeout == 0 {
		server.IdleTimeout = time.Minute
	}
	hooks := new(shutdownHooks)
	base := server.BaseContext
	// Closing a connection cancels its request only once the handler has read the body.
	abandoned := make(chan struct{})
	abandon := sync.OnceFunc(func() { close(abandoned) })
	defer abandon()
	server.BaseContext = func(ln net.Listener) context.Context {
		parent := context.Background()
		if base != nil {
			parent = base(ln)
		}
		parent, cancel := context.WithCancel(parent)
		go func() {
			defer cancel()
			<-abandoned
		}()
		return context.WithValue(parent, shutdownKey{}, hooks)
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
	shutdown = append(shutdown, hooks.drain)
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
		abandon() // A shutdown hook may wait for a handler.
	}
	if stopped := <-done; !errors.Is(stopped, http.ErrServerClosed) {
		err = errors.Join(err, stopped)
	}
	for range shutdown {
		err = errors.Join(err, <-extra)
	}
	return errors.Join(err, hooks.lateErrors())
}

type shutdownKey struct{}

// shutdownHooks collects what handlers register while the server runs.
type shutdownHooks struct {
	hooks map[any]func(context.Context) error
	mu    sync.Mutex
	late  context.Context //nolint:containedctx // A handler that starts during shutdown shares its deadline.
	errs  error
}

// OnShutdown runs hook when the Serve call that accepted this request stops,
// and Serve waits for it. A handler can call it on every request. Only the first
// hook for an owner counts. During shutdown it runs a new hook before returning,
// so the owner can refuse the request. It reports false under any other server.
func OnShutdown(ctx context.Context, owner any, hook func(context.Context) error) bool { //nolint:contextcheck // The hook outlives its request.
	s, ok := ctx.Value(shutdownKey{}).(*shutdownHooks)
	if !ok {
		return false
	}
	s.mu.Lock()
	_, known := s.hooks[owner]
	if !known {
		if s.hooks == nil {
			s.hooks = map[any]func(context.Context) error{}
		}
		var once sync.Once
		var err error
		s.hooks[owner] = func(ctx context.Context) error {
			once.Do(func() { err = hook(ctx) })
			return err
		}
	}
	run, stopping := s.hooks[owner], s.late
	s.mu.Unlock()
	if stopping == nil {
		return true
	}
	// Shutdown may have collected its hooks already. Wait for this one.
	err := run(stopping) //nolint:contextcheck // The hook shares the shutdown deadline.
	if !known {
		s.mu.Lock()
		s.errs = errors.Join(s.errs, err)
		s.mu.Unlock()
	}
	return true
}

// lateErrors reports hooks that started too late for drain. Read it once the
// server has no handlers left.
func (s *shutdownHooks) lateErrors() error {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.errs
}

func (s *shutdownHooks) drain(ctx context.Context) error {
	s.mu.Lock()
	s.late = ctx
	hooks := slices.Collect(maps.Values(s.hooks))
	s.mu.Unlock()
	errs := make([]error, len(hooks))
	var running sync.WaitGroup
	for i, hook := range hooks {
		running.Go(func() { errs[i] = hook(ctx) })
	}
	running.Wait()
	return errors.Join(errs...)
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
