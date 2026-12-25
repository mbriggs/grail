package main

import (
	"context"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"log/slog"
	"maps"
	"net"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync/atomic"
	"time"

	"github.com/mbriggs/grail/internal/queryfiles"
)

type sourceStamp struct {
	modified time.Time
	size     int64
}

type sourceTree map[string]sourceStamp

// Views already reload per request. A template save must not restart the worker.
// Assets are embedded, so a stylesheet edit needs a new build. So are the templates
// of a mailer or a component package.
func (c cli) serverSources() (sourceTree, error) {
	if c.scan != nil {
		return c.scan()
	}
	files := sourceTree{}
	root := c.dir
	if root == "" {
		root = "."
	}
	err := filepath.WalkDir(root, func(path string, entry fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		name := entry.Name()
		if entry.IsDir() {
			if path != root && ignoredDir(name) {
				return fs.SkipDir
			}
			return nil
		}
		if !buildInput(name) && !c.asset(path) && !c.embeddedTemplate(path) {
			return nil
		}
		info, err := entry.Info()
		if os.IsNotExist(err) {
			return nil
		}
		if err != nil {
			return err
		}
		files[path] = sourceStamp{info.ModTime(), info.Size()}
		return nil
	})
	return files, err
}

func ignoredDir(name string) bool {
	switch name {
	case "vendor", "node_modules", "tmp", "testdata":
		return true
	}
	return strings.HasPrefix(name, ".")
}

func (c cli) asset(path string) bool {
	rel, err := filepath.Rel(c.path("web/assets"), path)
	return err == nil && filepath.IsLocal(rel) && !strings.HasPrefix(filepath.Base(rel), ".")
}

func (c cli) embeddedTemplate(path string) bool {
	if name := filepath.Base(path); filepath.Ext(name) != ".grail" || strings.HasPrefix(name, ".") {
		return false
	}
	rel, err := filepath.Rel(c.path("web/views"), path)
	return err != nil || !filepath.IsLocal(rel)
}

type serverBuild struct {
	ready     string // The app writes its address here after it starts listening.
	stop      context.CancelFunc
	done      chan childExit
	processes []*exec.Cmd
	exited    *atomic.Bool // Set when the first process stops.
	reload    bool         // Keep what each process prints, to explain a failure.
}

// start runs the pair. It calls retire when one stops, before it stops the
// other.
func (b serverBuild) start(retire func()) {
	for i, cmd := range b.processes {
		go func() {
			exit := childExit{output: &outputTail{}, worker: i > 0}
			finish := func() {}
			if b.reload {
				finish = exit.output.follow(cmd)
			}
			exit.err = serveProcess(cmd)
			// Settle who stopped first before stopping the other.
			if exit.first = b.exited.CompareAndSwap(false, true); exit.first {
				retire()
			}
			b.stop()
			finish()
			b.done <- exit
		}()
	}
}

func (b serverBuild) wait() error {
	var err error
	for range b.processes {
		err = errors.Join(err, (<-b.done).err)
	}
	return err
}

func (b serverBuild) drain() error {
	if b.stop == nil {
		return nil // Still waiting for the first successful build.
	}
	b.stop()
	return b.wait()
}

// watchServer keeps the public address across restarts. Each app listens on
// a private address behind it.
func (c cli) watchServer(ctx context.Context, dir, addr, worker string) error {
	trust, err := newProxyTrust(c.getenv("GRAIL_TRUSTED_PROXIES"))
	if err != nil {
		return err
	}
	gate := newDevGate(c.serverSources)
	trust.source = newAppSource(c.dir, c.getenv)
	gate.source = trust.source
	ln, err := new(net.ListenConfig).Listen(ctx, "tcp", addr)
	if err != nil {
		return err
	}
	defer serveProxy(ctx, ln, gate)()
	c.trust = trust
	return c.watchBuilds(ctx, dir, worker, gate)
}

// Requests in progress use the proxy while the app drains. Close it last.
func serveProxy(ctx context.Context, ln net.Listener, gate http.Handler) func() {
	ctx, cancel := context.WithCancel(context.WithoutCancel(ctx))
	server := &http.Server{
		Handler:           gate,
		ReadHeaderTimeout: 5 * time.Second, // The app owns body and response timeouts, including long uploads.
		IdleTimeout:       time.Minute,
		BaseContext:       func(net.Listener) context.Context { return ctx },
	}
	slog.Info("listening", "addr", ln.Addr().String())
	done := make(chan struct{})
	go func() {
		defer close(done)
		if err := server.Serve(ln); !errors.Is(err, http.ErrServerClosed) {
			slog.Error("development proxy stopped", "error", err)
		}
	}()
	return func() {
		cancel()
		if err := server.Close(); err != nil {
			slog.Error("close development proxy", "error", err)
		}
		<-done
	}
}

func (c cli) watchBuilds(ctx context.Context, dir, worker string, gate *devGate) error {
	c.scan = gate.scan // Order every build snapshot against incoming requests.
	files, err := c.serverSources()
	if err != nil {
		return err
	}
	// Windows locks the executable while it runs. Alternate two build directories.
	slot := "a"
	var current serverBuild
	for {
		build, snapshot, err := c.rebuildServer(ctx, filepath.Join(dir, slot), "127.0.0.1:0", worker)
		if snapshot != nil {
			files = snapshot
		}
		starting := startup{gate: gate, trust: c.trust}
		if err != nil {
			if ctx.Err() != nil {
				return current.drain()
			}
			if fatal := current.buildFailure(err, files, snapshot == nil); fatal != nil {
				return fatal
			}
			starting.failure = failureText(err)
		} else if build.done != nil {
			gate.retire()
			drainErr := current.drain()
			if ctx.Err() != nil {
				build.stop()
				return drainErr
			}
			if drainErr != nil {
				fmt.Fprintln(os.Stderr, "previous server exited:", drainErr)
			}
			current = build
			current.start(gate.retireApp)
			starting.exited, starting.ready, starting.deadline = current.exited, current.ready, time.Now().Add(startupLimit)
			slot = nextBuildSlot(slot)
		}
		if err == nil && build.done == nil {
			files = nil // Edits overtook this build. Build whatever is there next.
		}
		files, err = c.waitForEdit(ctx, &current, files, &starting)
		if files == nil {
			return err
		}
	}
}

func (b serverBuild) buildFailure(err error, files sourceTree, generation bool) error {
	if b.done != nil {
		fmt.Fprintln(os.Stderr, "keeping previous build:", err)
		return nil
	}
	// Source edits can repair invalid SQL and compiler errors. Report setup
	// failures such as a missing tool or a non-executable package directly.
	if _, compiler := errors.AsType[*exec.ExitError](err); len(files) == 0 || !generation && !compiler {
		return err
	}
	fmt.Fprintln(os.Stderr, "waiting for a source edit before starting:", err)
	return nil
}

func (c cli) waitForEdit(ctx context.Context, current *serverBuild, files sourceTree, starting *startup) (sourceTree, error) {
	probe := time.NewTicker(25 * time.Millisecond)
	defer probe.Stop()
	timer := time.NewTicker(250 * time.Millisecond)
	defer timer.Stop()
	var pending sourceTree
	for {
		select {
		case exit := <-current.done:
			if waiting, err := starting.collect(ctx, current, files, exit); !waiting {
				return nil, err
			}
		case <-ctx.Done():
			return nil, current.drain()
		case <-probe.C:
			starting.publish(files)
		case <-timer.C:
			next, stable := stableSources(starting.gate, files, pending)
			if stable {
				return next, nil
			}
			pending = next
		}
	}
}

// Allow for slow startup work such as warming a cache.
const startupLimit = 30 * time.Second

// startup publishes one build's outcome once its app listens or fails.
type startup struct {
	deadline time.Time
	gate     *devGate
	exited   *atomic.Bool
	ready    string
	failure  string
	trust    proxyTrust
	done     bool
}

func (s *startup) publish(files sourceTree) {
	if s.done {
		return
	}
	if s.ready == "" {
		if s.failure != "" {
			s.gate.settle(files, nil, s.failure)
		}
		s.done = true
		return
	}
	if s.exited.Load() {
		return // The reason follows.
	}
	if addr, err := os.ReadFile(s.ready); err == nil {
		s.gate.settle(files, s.trust.app(string(addr)), "")
		if s.exited.Load() {
			s.gate.retireApp()
		}
		s.done = true
		return
	}
	if s.failure == "" && time.Now().After(s.deadline) {
		// Keep watching. A slow app can still report its address.
		s.failure = "The app has not started listening. Serve it with web.Serve, or run bin/grail server --no-reload."
		fmt.Fprintln(os.Stderr, s.failure)
		s.gate.settle(files, nil, s.failure)
	}
}

// buildError keeps the compiler output for the browser.
type buildError struct {
	error
	output string
}

func (e *buildError) Unwrap() error { return e.error }

func failureText(err error) string {
	if build, ok := errors.AsType[*buildError](err); ok && build.output != "" {
		return build.output
	}
	return err.Error()
}

// outputHead keeps the first errors, which usually explain the rest.
type outputHead struct{ strings.Builder }

func (o *outputHead) Write(p []byte) (int, error) {
	if room := 32<<10 - o.Len(); room > 0 {
		o.Builder.Write(p[:min(room, len(p))])
	}
	return len(p), nil
}

func nextBuildSlot(current string) string {
	if current == "b" {
		return "a"
	}
	return "b"
}

func buildInput(name string) bool {
	if strings.HasPrefix(name, ".") || strings.HasSuffix(name, "_test.go") {
		return false
	}
	return strings.HasSuffix(name, ".go") || queryfiles.Is(name) || name == "go.mod" || name == "go.sum" || name == "grail.json"
}

// Both binaries must build before the healthy pair is interrupted.
func (c cli) rebuildServer(ctx context.Context, dir, addr, worker string) (serverBuild, sourceTree, error) {
	snapshot, err := c.refreshedSources(ctx)
	if err != nil {
		return serverBuild{}, nil, err
	}
	var output outputHead
	c.buildLog = io.MultiWriter(os.Stderr, &output)
	replacement, err := c.compileServer(ctx, dir, addr, worker, true)
	if err != nil {
		return serverBuild{}, snapshot, &buildError{err, output.String()}
	}
	// Coalesce edits made during generation or compilation, including startup.
	latest, err := c.serverSources()
	if err != nil || !maps.Equal(latest, snapshot) {
		replacement.stop()
		return serverBuild{}, snapshot, err
	}
	return replacement, snapshot, nil
}

// collect waits for both results after a process stops. If it failed, the server
// keeps the public address so the browser can show why, and collect reports
// that it is waiting for an edit.
func (s *startup) collect(ctx context.Context, current *serverBuild, files sourceTree, exit childExit) (waiting bool, err error) {
	left := len(current.processes) - 1
	err = exit.err
	for ; !exit.first; left-- {
		exit = <-current.done
		err = errors.Join(err, exit.err)
	}
	crashed := exit.err != nil && ctx.Err() == nil
	if crashed {
		// Publish first. The other can drain slowly, and a paused terminal
		// blocks the message.
		s.crash(files, crashText(exit))
		fmt.Fprintln(os.Stderr, "waiting for a source edit to start again:", exit.err)
	}
	for ; left > 0; left-- {
		peer := <-current.done
		if err = errors.Join(err, peer.err); crashed && peer.err != nil {
			fmt.Fprintln(os.Stderr, "while stopping:", peer.err)
		}
	}
	if !crashed {
		return false, err
	}
	*current = serverBuild{}
	return true, nil
}

func (s *startup) crash(files sourceTree, failure string) {
	if s.ready == "" && s.failure != "" {
		s.publish(files) // A newer edit doesn't build. That is what to fix.
		return
	}
	s.gate.settle(files, nil, failure)
	s.done = true
}

func stableSources(gate *devGate, files, pending sourceTree) (sourceTree, bool) {
	next, err := gate.scan()
	if err != nil {
		fmt.Fprintln(os.Stderr, err)
		return pending, false
	}
	if maps.Equal(files, next) {
		return nil, false
	}
	if !maps.Equal(pending, next) {
		return next, false
	}
	return next, true
}
