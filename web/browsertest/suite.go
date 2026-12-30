package browsertest

import (
	"cmp"
	"context"
	"crypto/rand"
	_ "embed"
	"encoding/json/v2"
	"errors"
	"flag"
	"fmt"
	"net"
	"net/http"
	"os"
	"os/exec"
	"os/signal"
	"path/filepath"
	"strings"
	"sync"
	"syscall"
	"testing"
	"time"
)

//go:embed suite.mjs
var client []byte

// launched is set by bin/browser. Otherwise go test ./... would run every browser test.
const launched = "GRAIL_BROWSER_SUITE"

// App says how to run the application for one Playwright test.
type App struct {
	// Env are the application's settings, such as DATABASE_URL. It gets nothing else from
	// this machine apart from PATH. Point its services at stand-ins here.
	Env map[string]string
	// Values reach the test as app.values, such as a session token or the ID of a record.
	Values map[string]string
	// Worker is the worker's package, such as ./cmd/worker. Empty starts none.
	Worker string
	// Dir is the folder that the web and the worker run in. The default is an empty one.
	Dir string
}

// A Suite runs an application's Playwright tests, each with its own copy of the application.
type Suite struct {
	ctx      context.Context //nolint:containedctx // It ends with Ctrl-C, or once Playwright has.
	stop     context.CancelFunc
	t        *testing.T
	root     string
	tmp      string
	programs map[string]func() (string, error)
	taken    map[string]bool // Addresses.
	mu       sync.Mutex

	// Playwright is the folder of the @playwright/test package. The default is the nearest
	// node_modules above the test's folder.
	Playwright string
}

// New prepares a suite. It skips the test unless bin/browser runs it, so call it before
// preparing a database. From here on Ctrl-C lets the databases go before the test
// ends, once a seed or setup that is running has returned.
func New(t *testing.T) *Suite {
	t.Helper()
	if os.Getenv(launched) == "" {
		t.Attr("grail.missing", launched)
		t.Skip("run bin/browser for the browser tests")
	}
	root, err := moduleRoot()
	if err != nil {
		t.Fatal(err)
	}
	signals, ignore := signal.NotifyContext(t.Context(), os.Interrupt, syscall.SIGTERM)
	t.Cleanup(ignore) // The last cleanup, so that an interrupt can't keep the others from running.
	ctx, stop := context.WithCancel(signals)
	return &Suite{ctx: ctx, stop: stop, t: t, root: root, tmp: t.TempDir(), programs: map[string]func() (string, error){}, taken: map[string]bool{}}
}

// Run starts Playwright with the arguments given to bin/browser and fails if a test does.
//
// It calls setup for each Playwright test, with the address that the application will have.
// The web and the worker stop when that test ends, and then everything that setup's t cleans
// up goes. Setup runs for several tests at once. If it fails, so does the whole run, even if
// Playwright tries the test again.
func (s *Suite) Run(setup func(t *testing.T, url string) App) {
	s.t.Helper()
	cli, err := s.playwright()
	if err != nil {
		s.t.Fatal(err)
	}
	if _, err = s.program("."); err != nil { // Before Playwright's clock starts.
		s.t.Fatal(err)
	}
	apps := &apps{suite: s, setup: setup, token: rand.Text(), running: map[string]*running{}}
	listener, err := new(net.ListenConfig).Listen(s.ctx, "tcp", "127.0.0.1:0")
	if err != nil {
		s.t.Fatal(err)
	}
	server := &http.Server{Handler: apps, ReadHeaderTimeout: 5 * time.Second}
	served := make(chan error, 1)
	go func() { served <- server.Serve(listener) }()
	err = s.runPlaywright(cli, "http://"+listener.Addr().String(), apps.token)
	s.stop() // An application that is still starting has no test anymore.
	apps.close()
	if closeErr := errors.Join(server.Close(), ignore(<-served, http.ErrServerClosed)); closeErr != nil {
		s.t.Error(closeErr)
	}
	if err != nil {
		s.t.Errorf("playwright: %v", err)
	}
}

func ignore(err, expected error) error {
	if errors.Is(err, expected) {
		return nil
	}
	return err
}

func (s *Suite) runPlaywright(cli, address, token string) error {
	module := filepath.Join(s.tmp, "suite.mjs")
	if err := os.WriteFile(module, client, 0600); err != nil {
		return err
	}
	// #nosec G204 -- The developer's own arguments and installation.
	cmd := exec.Command("node", append([]string{cli, "test"}, flag.Args()...)...) //nolint:noctx // stopGently ends it.
	cmd.Env = append(os.Environ(), "GRAIL_BROWSER_MODULE="+fileURL(module), "GRAIL_BROWSER_APPS="+address, "GRAIL_BROWSER_TOKEN="+token)
	cmd.Stdout, cmd.Stderr = os.Stdout, os.Stderr
	ownGroup(cmd) // A second interrupt, straight from the terminal, would end its cleanup.
	if err := cmd.Start(); err != nil {
		return err
	}
	defer endGroup(cmd)
	var err error
	exited := make(chan struct{})
	go func() {
		err = cmd.Wait()
		close(exited)
	}()
	select {
	case <-exited:
		return err
	case <-s.ctx.Done():
		stopGently(cmd, exited, 15*time.Second)
		return errors.New("interrupted")
	}
}

// playwright finds the command-line program of @playwright/test.
func (s *Suite) playwright() (string, error) {
	if s.Playwright != "" {
		dir, err := filepath.Abs(s.Playwright)
		if err != nil {
			return "", err
		}
		cli := filepath.Join(dir, "cli.js")
		_, err = os.Stat(cli)
		return cli, err
	}
	here, err := os.Getwd()
	if err != nil {
		return "", err
	}
	if dir := above(here, "node_modules/@playwright/test/cli.js"); dir != "" {
		return filepath.Join(dir, "node_modules/@playwright/test/cli.js"), nil
	}
	return "", fmt.Errorf("playwright isn't installed. Run\n  npm --prefix %s install\n  npm --prefix %s exec playwright install chromium", here, here)
}

func moduleRoot() (string, error) {
	here, err := os.Getwd()
	if err != nil {
		return "", err
	}
	if root := above(here, "go.mod"); root != "" {
		return root, nil
	}
	return "", errors.New("browsertest: no go.mod above " + here)
}

// above returns the nearest folder that has the file, starting with dir.
func above(dir, file string) string {
	for {
		if _, err := os.Stat(filepath.Join(dir, file)); err == nil {
			return dir
		}
		parent := filepath.Dir(dir)
		if parent == dir {
			return ""
		}
		dir = parent
	}
}

// program builds a package of the application the first time it's needed.
func (s *Suite) program(pkg string) (string, error) {
	s.mu.Lock()
	build := s.programs[pkg]
	if build == nil {
		path := filepath.Join(s.tmp, fmt.Sprintf("program%d.exe", len(s.programs)))
		build = sync.OnceValues(func() (string, error) {
			// #nosec G204 -- The test names a package of its own application.
			cmd := exec.CommandContext(s.ctx, "go", "build", "-o", path, pkg)
			cmd.Dir = s.root
			if out, err := cmd.CombinedOutput(); err != nil { //nolint:forbidigo // Nothing parses it.
				return "", fmt.Errorf("go build %s: %w\n%s", pkg, err, out)
			}
			return path, nil
		})
		s.programs[pkg] = build
	}
	s.mu.Unlock()
	return build()
}

// apps answers the tests' requests. A test asks for an application and keeps the response
// open, so its application also stops if Playwright's process dies.
type apps struct {
	suite   *Suite
	setup   func(*testing.T, string) App
	token   string
	mu      sync.Mutex
	closed  bool
	wait    sync.WaitGroup
	running map[string]*running
}

// running is an application that one test uses.
type running struct {
	release func()
	over    chan struct{}
	passed  bool // Set before over closes.
}

// description is what a test learns about its application.
type description struct {
	ID     string            `json:"id"`
	URL    string            `json:"url"`
	Mail   string            `json:"mail"`
	Logs   []string          `json:"logs"`
	Values map[string]string `json:"values"`
}

func (a *apps) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	switch {
	case r.Header.Get("Authorization") != "Bearer "+a.token:
		w.WriteHeader(http.StatusForbidden)
	case r.Method == http.MethodPost:
		a.start(w, r)
	case r.Method == http.MethodDelete:
		a.stop(w, strings.TrimPrefix(r.URL.Path, "/"))
	default:
		w.WriteHeader(http.StatusMethodNotAllowed)
	}
}

func (a *apps) start(w http.ResponseWriter, r *http.Request) {
	released := make(chan struct{})
	app := &running{release: sync.OnceFunc(func() { close(released) }), over: make(chan struct{})}
	id := rand.Text()
	if !a.admit(id, app) {
		http.Error(w, "the browser tests are ending", http.StatusServiceUnavailable)
		return
	}
	ready := make(chan description, 1)
	go func() { //nolint:contextcheck // The application lives as long as its test, which has its own context.
		defer a.wait.Done()
		defer close(app.over) // Also after t.Fatal, which ends the subtest's goroutine.
		app.passed = a.suite.t.Run(cmp.Or(r.URL.Query().Get("title"), "app"), func(t *testing.T) {
			told := a.suite.launch(t, a.setup)
			told.ID = id
			ready <- told
			<-released
		})
	}()
	select {
	case told := <-ready:
		if err := json.MarshalWrite(w, told); err == nil {
			_, _ = w.Write([]byte("\n"))
			_ = http.NewResponseController(w).Flush()
		}
	case <-app.over:
		http.Error(w, "the application didn't start. The reason is at the end of the output", http.StatusInternalServerError)
		return
	case <-r.Context().Done():
	}
	select {
	case <-r.Context().Done():
	case <-released:
	}
	app.release()
	<-app.over
}

func (a *apps) admit(id string, app *running) bool {
	a.mu.Lock()
	defer a.mu.Unlock()
	if a.closed {
		return false
	}
	a.running[id] = app
	a.wait.Add(1)
	return true
}

func (a *apps) stop(w http.ResponseWriter, id string) {
	a.mu.Lock()
	app := a.running[id]
	delete(a.running, id)
	a.mu.Unlock()
	if app == nil {
		w.WriteHeader(http.StatusNotFound)
		return
	}
	app.release()
	<-app.over
	if !app.passed {
		http.Error(w, "the application failed. The reason is at the end of the output", http.StatusInternalServerError)
	}
}

// close ends every application and waits, since a subtest can't outlive its test.
func (a *apps) close() {
	a.mu.Lock()
	a.closed = true
	for _, app := range a.running {
		app.release()
	}
	a.mu.Unlock()
	a.wait.Wait()
}
