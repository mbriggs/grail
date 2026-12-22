package main

import (
	"bufio"
	"context"
	"errors"
	"fmt"
	"io"
	"maps"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/mbriggs/grail/web"
)

func settleEdit(t *testing.T, gate *devGate, tree *fakeTree, size int64, app http.Handler, failure string) {
	t.Helper()
	tree.edit(size)
	files, err := gate.scan()
	if err != nil {
		t.Fatal(err)
	}
	gate.settle(files, app, failure)
}

type fakeTree struct {
	files sourceTree
	mu    sync.Mutex
}

func (f *fakeTree) edit(size int64) sourceTree {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.files = sourceTree{"main.go": {size: size}}
	return maps.Clone(f.files)
}

func (f *fakeTree) read() (sourceTree, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	return maps.Clone(f.files), nil
}

func page(text string) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) { _, _ = io.WriteString(w, text) })
}

func serveLocal(t *testing.T, h http.Handler, method string, header ...[2]string) *httptest.ResponseRecorder {
	t.Helper()
	r := httptest.NewRequestWithContext(t.Context(), method, "http://localhost:3000/products", nil)
	r.RemoteAddr = "127.0.0.1:5000"
	r.Header.Set("Accept", "text/html")
	for _, h := range header {
		if h[0] == "Host" {
			r.Host = h[1]
		} else {
			r.Header.Set(h[0], h[1])
		}
	}
	w := httptest.NewRecorder()
	h.ServeHTTP(w, r)
	return w
}

// A form held by a failed build must stay unsent even if the repair
// finishes before its goroutine runs again.
func TestGateHoldsRequests(t *testing.T) {
	t.Parallel()
	tree := &fakeTree{}
	gate := newDevGate(tree.read)
	first := tree.edit(1)
	gate.admit()
	gate.settle(first, page("one"), "")
	if serveLocal(t, gate, "GET").Body.String() != "one" {
		t.Fatal("first build was not served")
	}
	broken := tree.edit(2)
	held := gate.admit()
	if held.settled() {
		t.Fatal("served an old build after an edit")
	}
	gate.settle(first, page("stale"), "")
	if held.settled() {
		t.Fatal("served an obsolete build")
	}
	gate.settle(broken, nil, "main.go:1: broken")
	var writes atomic.Int32
	settleEdit(t, gate, tree, 3, http.HandlerFunc(func(http.ResponseWriter, *http.Request) { writes.Add(1) }), "")
	if !held.settled() || held.app != nil {
		t.Fatal("a later repair replaced the failed attempt")
	}
	settleEdit(t, gate, tree, 4, nil, "main.go:1: broken")
	if w := serveLocal(t, gate, "POST"); w.Code != 503 || writes.Load() != 0 || !strings.Contains(w.Body.String(), "was not sent") || strings.Contains(w.Body.String(), buildHeader) {
		t.Fatal(w.Code, w.Body.String())
	}
	if w := serveLocal(t, gate, "GET"); !strings.Contains(w.Body.String(), "main.go:1: broken") || w.Header().Get("Cache-Control") != "no-store" {
		t.Fatal(w.Body.String())
	}
}

// Undoing an edit starts no build, so the waiting request needs the last one.
func TestGateUndoneEdit(t *testing.T) {
	t.Parallel()
	tree := &fakeTree{}
	gate := newDevGate(tree.read)
	settleEdit(t, gate, tree, 1, page("one"), "")
	tree.edit(2)
	held := gate.admit()
	tree.edit(1)
	if _, err := gate.scan(); err != nil || !held.settled() || serveLocal(t, gate, "GET").Body.String() != "one" {
		t.Fatal("undone edit left the request waiting", err)
	}
}

func TestGateProgress(t *testing.T) {
	t.Parallel()
	tree := &fakeTree{}
	gate := newDevGate(tree.read)
	gate.progress = time.Millisecond
	files := tree.edit(1)
	if w := serveLocal(t, gate, "GET", [2]string{"Sec-Fetch-Mode", "navigate"}); w.Code != 503 || !strings.Contains(w.Body.String(), "Rebuilding") {
		t.Fatal(w.Code, w.Body.String())
	}
	got := make(chan string)
	// A Turbo visit cannot use the status page, so it waits.
	go func() { got <- serveLocal(t, gate, "GET", [2]string{"Sec-Fetch-Mode", "cors"}).Body.String() }()
	select {
	case body := <-got:
		t.Fatalf("answered before the build: %q", body)
	case <-time.After(20 * time.Millisecond):
	}
	gate.settle(files, page("built"), "")
	if body := <-got; body != "built" {
		t.Fatal(body)
	}
	if w := serveLocal(t, gate, "GET", [2]string{buildHeader, "1"}); w.Code != http.StatusNoContent {
		t.Fatal(w.Code)
	}
	if w := serveLocal(t, gate, "GET", [2]string{buildHeader, "x"}); w.Code != http.StatusBadRequest {
		t.Fatal(w.Code)
	}
}

func TestBuildOutputStaysLocal(t *testing.T) {
	t.Parallel()
	tree := &fakeTree{}
	gate := newDevGate(tree.read)
	settleEdit(t, gate, tree, 1, nil, `secret <b>source</b>`)
	for _, host := range []string{"localhost:3000", "127.0.0.1:3000", "[::1]:3000", "shop.localhost"} {
		if body := serveLocal(t, gate, "GET", [2]string{"Host", host}).Body.String(); !strings.Contains(body, "secret &lt;b&gt;") {
			t.Errorf("%s: %s", host, body)
		}
	}
	for _, header := range [][2]string{
		{"Host", "rebound.example:3000"}, {"Host", "192.168.1.4:3000"}, {"Host", "localhost.example"},
		{"X-Forwarded-For", "203.0.113.4"}, {"Forwarded", "for=203.0.113.4"},
	} {
		if w := serveLocal(t, gate, "GET", header); w.Code != 503 || strings.Contains(w.Body.String(), "secret") {
			t.Errorf("%v: %d %s", header, w.Code, w.Body.String())
		}
	}
	r := httptest.NewRequestWithContext(t.Context(), "GET", "http://localhost:3000/", nil)
	r.RemoteAddr = "192.168.1.9:5000"
	w := httptest.NewRecorder()
	gate.ServeHTTP(w, r)
	if strings.Contains(w.Body.String(), "secret") {
		t.Error("another device read the build output")
	}
}

// Send requests through a real app handler, so its own proxy rules decide.
func TestProxyIdentity(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name, trusted, peer, want string
		header                    http.Header
	}{
		{name: "direct", peer: "192.168.1.9:80", want: "192.168.1.9 false"},
		{name: "forged", peer: "192.168.1.9:80", want: "192.168.1.9 false", header: http.Header{"X-Forwarded-For": {"10.9.9.9"}, "X-Forwarded-Proto": {"https"}}},
		{name: "upstream", trusted: "127.0.0.1/32", peer: "127.0.0.1:80", want: "203.0.113.4 true", header: http.Header{"X-Forwarded-For": {"203.0.113.4"}, "X-Forwarded-Proto": {"https"}}},
		{name: "missing client", trusted: "127.0.0.1/32", peer: "127.0.0.1:80", want: "Invalid forwarded address.\n", header: http.Header{"X-Forwarded-Proto": {"https"}}},
		{name: "incomplete upstream", trusted: "127.0.0.1/32", peer: "127.0.0.1:80", want: "Invalid forwarded protocol.\n"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			trust, err := newProxyTrust(tc.trusted)
			if err != nil {
				t.Fatal(err)
			}
			app, err := web.TrustProxies(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if r.Host != "shop.localhost:3000" || r.URL.RawQuery != "a=1;b=%zz" || r.Header.Get("Origin") != "http://shop.localhost:3000" {
					t.Errorf("changed request: %s %s %v", r.Host, r.URL.RawQuery, r.Header)
				}
				w.Header().Set("Client", fmt.Sprint(web.RemoteIP(r), " ", web.IsHTTPS(r)))
			}), trust.env)
			if err != nil {
				t.Fatal(err)
			}
			backend := httptest.NewServer(app)
			defer backend.Close()
			r := httptest.NewRequestWithContext(t.Context(), "GET", "http://shop.localhost:3000/x?a=1;b=%zz", nil)
			maps.Copy(r.Header, tc.header)
			r.Header.Set("Origin", "http://shop.localhost:3000")
			r.RemoteAddr = tc.peer
			w := httptest.NewRecorder()
			trust.app(backend.Listener.Addr().String()).ServeHTTP(w, r)
			if got := w.Header().Get("Client") + w.Body.String(); got != tc.want {
				t.Errorf("got %q, want %q", got, tc.want)
			}
		})
	}
	if _, err := newProxyTrust("nonsense"); err == nil {
		t.Error("accepted an invalid proxy")
	}
}

// Both kinds of live update must reach the browser before the response ends.
func TestProxyStreams(t *testing.T) {
	t.Parallel()
	release := make(chan struct{})
	backend := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Upgrade") == "" {
			_, _ = io.WriteString(w, "data: first\n\n")
			_ = http.NewResponseController(w).Flush()
			<-release
			return
		}
		conn, rw, err := http.NewResponseController(w).Hijack()
		if err != nil {
			t.Error(err)
			return
		}
		defer func() { _ = conn.Close() }()
		_, _ = rw.WriteString("HTTP/1.1 101 Switching Protocols\r\nConnection: Upgrade\r\nUpgrade: websocket\r\n\r\n")
		_ = rw.Flush()
		line, _ := rw.ReadString('\n')
		_, _ = rw.WriteString("echo " + line)
		_ = rw.Flush()
	}))
	defer backend.Close()
	defer close(release)
	trust, err := newProxyTrust("")
	if err != nil {
		t.Fatal(err)
	}
	front := httptest.NewServer(trust.app(backend.Listener.Addr().String()))
	defer front.Close()
	for _, tc := range []struct{ header, send, want string }{
		{"", "", "data: first\n"},
		{"Connection: Upgrade\r\nUpgrade: websocket\r\n", "hello\n", "echo hello\n"},
	} {
		conn, err := new(net.Dialer).DialContext(t.Context(), "tcp", front.Listener.Addr().String())
		if err != nil {
			t.Fatal(err)
		}
		_ = conn.SetDeadline(time.Now().Add(10 * time.Second))
		_, _ = io.WriteString(conn, "GET / HTTP/1.1\r\nHost: localhost\r\n"+tc.header+"\r\n")
		lines := bufio.NewReader(conn)
		for {
			line, err := lines.ReadString('\n')
			if err != nil {
				t.Fatalf("missing %q: %v", tc.want, err)
			}
			if line == tc.want {
				break
			}
			if line == "\r\n" {
				// A client speaks only after the server accepts the upgrade.
				_, _ = io.WriteString(conn, tc.send)
			}
		}
		_ = conn.Close()
	}
}

const proxyFixture = `package main

import (
	"embed"
	"net"
	"net/http"
	"os"
)

//go:embed web/assets
var files embed.FS

const heading = "first"

func main() {
	ln, err := net.Listen("tcp", os.Getenv("GRAIL_ADDR"))
	if err != nil { panic(err) }
	http.HandleFunc("GET /", func(w http.ResponseWriter, r *http.Request) {
		css, _ := files.ReadFile("web/assets/app.css")
		w.Write([]byte(heading + " " + string(css)))
	})
	http.HandleFunc("POST /", func(w http.ResponseWriter, r *http.Request) {
		f, _ := os.OpenFile("writes", os.O_APPEND|os.O_CREATE|os.O_WRONLY, 0600)
		f.WriteString("x")
		f.Close()
	})
	ready := os.Getenv("GRAIL_READY_FILE")
	os.WriteFile(ready+".tmp", []byte(ln.Addr().String()), 0600)
	os.Rename(ready+".tmp", ready)
	http.Serve(ln, nil)
}
`

func proxyApp(t *testing.T) cli {
	t.Helper()
	dir := t.TempDir()
	if err := os.MkdirAll(filepath.Join(dir, "web/assets"), 0700); err != nil {
		t.Fatal(err)
	}
	for name, text := range map[string]string{
		"go.mod": "module demo\ngo 1.27\n", "main.go": proxyFixture, "web/assets/app.css": "red",
		"grail.json": `{"records":[{"package":"database","output":"db/queries.gen.go","tables":[]}]}`,
	} {
		if err := os.WriteFile(filepath.Join(dir, name), []byte(text), 0600); err != nil {
			t.Fatal(err)
		}
	}
	trust, err := newProxyTrust("")
	if err != nil {
		t.Fatal(err)
	}
	return cli{dir: dir, trust: trust, env: map[string]string{"GOWORK": "off", "GRAIL_ENV": "development"}}
}

// Edit a running app and request it at once, before the watcher's next poll.
func TestDevelopmentProxy(t *testing.T) {
	t.Parallel()
	app := proxyApp(t)
	write := func(name, text string) {
		t.Helper()
		if err := os.WriteFile(app.path(name), []byte(text), 0600); err != nil {
			t.Fatal(err)
		}
	}
	ctx, cancel := context.WithTimeout(t.Context(), time.Minute)
	defer cancel()
	gate := newDevGate(app.serverSources)
	front := httptest.NewServer(gate)
	defer front.Close()
	done := make(chan error, 1)
	go func() { done <- app.watchBuilds(ctx, t.TempDir(), "", gate) }()
	send := func(method string, status int, want string) {
		t.Helper()
		r, requestErr := http.NewRequestWithContext(ctx, method, front.URL, nil)
		if requestErr != nil {
			t.Fatal(requestErr)
		}
		resp, sendErr := front.Client().Do(r)
		if sendErr != nil {
			t.Fatal(sendErr)
		}
		body, readErr := io.ReadAll(resp.Body)
		_ = resp.Body.Close()
		if readErr != nil || resp.StatusCode != status || !strings.Contains(string(body), want) {
			t.Fatalf("%s: got %d %q %v, want %d %q", method, resp.StatusCode, body, readErr, status, want)
		}
	}
	send("GET", 200, "first red")
	write("web/assets/app.css", "blue!")
	send("GET", 200, "first blue!")
	write("main.go", proxyFixture+"\nvar _ = missingValue\n")
	send("POST", 503, "missingValue")
	send("GET", 503, "missingValue")
	write("main.go", strings.Replace(proxyFixture, `"first"`, `"second"`, 1))
	send("GET", 200, "second blue!")
	send("POST", 200, "")
	writes, err := readSource(app.dir, "writes")
	if err != nil || string(writes) != "x" {
		t.Fatalf("form ran %d times: %v", len(writes), err)
	}
	cancel()
	if err := <-done; err != nil {
		t.Fatal(err)
	}
}

// Save a repair after the build fails but before the failure is published.
func TestGateFailureOutlivesRepair(t *testing.T) {
	t.Parallel()
	tree := &fakeTree{}
	gate := newDevGate(tree.read)
	broken := tree.edit(1)
	held := gate.admit()
	repair := tree.edit(2)
	later := gate.admit()
	gate.settle(broken, nil, "broken")
	if !held.settled() || held.app != nil || later.settled() {
		t.Fatal("the failure did not reach exactly the requests that waited for it")
	}
	gate.settle(repair, page("repaired"), "")
	if held.app != nil || !later.settled() || later.app == nil {
		t.Fatal("the repair changed the failed request")
	}
}

// Restoring the old files must not send requests to a stopped app.
func TestGateForgetsStoppedApp(t *testing.T) {
	t.Parallel()
	tree := &fakeTree{}
	gate := newDevGate(tree.read)
	settleEdit(t, gate, tree, 1, page("stopped"), "")
	tree.edit(2)
	gate.admit()
	gate.retire()
	restored := tree.edit(1)
	held := gate.admit()
	if held.settled() {
		t.Fatal("used an app that has stopped")
	}
	gate.settle(restored, page("rebuilt"), "")
	if body := serveLocal(t, gate, "GET").Body.String(); body != "rebuilt" {
		t.Fatal(body)
	}
}

// A slow app reports its failure even if files change as time runs out, and
// can still start later.
func TestStartupDeadline(t *testing.T) {
	t.Parallel()
	tree := &fakeTree{}
	gate := newDevGate(tree.read)
	files := tree.edit(1)
	gate.admit()
	ready := filepath.Join(t.TempDir(), "address")
	starting := startup{gate: gate, ready: ready, exited: new(atomic.Bool)}
	tree.edit(2)
	starting.publish(files)
	tree.edit(1)
	starting.publish(files)
	if w := serveLocal(t, gate, "GET"); !strings.Contains(w.Body.String(), "has not started listening") {
		t.Fatal(w.Body.String())
	}
	backend := httptest.NewServer(page("late"))
	defer backend.Close()
	if err := os.WriteFile(ready, []byte(backend.Listener.Addr().String()), 0600); err != nil {
		t.Fatal(err)
	}
	starting.publish(files)
	if body := serveLocal(t, gate, "GET").Body.String(); body != "late" || !starting.done {
		t.Fatal(body)
	}
}

// An edit that arrives during a build and is undone at once discards the
// build without leaving a difference for the watcher to notice.
func TestDiscardedBuild(t *testing.T) {
	t.Parallel()
	app := proxyApp(t)
	out := t.TempDir()
	discarded := make(chan struct{})
	edited := false
	gate := newDevGate(func() (sourceTree, error) {
		tree, err := app.serverSources()
		if _, statErr := os.Stat(filepath.Join(out, "a", "app")); statErr == nil && !edited {
			edited = true
			tree["undone.go"] = sourceStamp{size: 1}
			close(discarded)
		}
		return tree, err
	})
	ctx, cancel := context.WithTimeout(t.Context(), 30*time.Second)
	defer cancel()
	done := make(chan error, 1)
	go func() { done <- app.watchBuilds(ctx, out, "", gate) }()
	select {
	case <-discarded:
	case <-ctx.Done():
		t.Fatal("no build finished")
	}
	held := gate.admit()
	select {
	case <-held.done:
	case <-time.After(15 * time.Second):
		t.Error("the discarded build was never replaced")
	}
	cancel()
	if err := <-done; err != nil {
		t.Fatal(err)
	}
}

// Closing the proxy releases a form that is still waiting for a build.
func TestProxyCloseReleasesRequests(t *testing.T) {
	t.Parallel()
	entered, released := make(chan string, 1), make(chan struct{})
	gate := http.HandlerFunc(func(_ http.ResponseWriter, r *http.Request) {
		entered <- r.Host
		<-r.Context().Done()
		close(released)
	})
	ln, err := new(net.ListenConfig).Listen(t.Context(), "tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	stop := serveProxy(t.Context(), ln, gate)
	conn, err := new(net.Dialer).DialContext(t.Context(), "tcp", ln.Addr().String())
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = conn.Close() }()
	_, _ = io.WriteString(conn, "POST / HTTP/1.1\r\nHost: localhost\r\nContent-Length: 100000\r\n\r\npartial")
	<-entered
	stop()
	select {
	case <-released:
	case <-time.After(5 * time.Second):
		t.Fatal("request outlived the proxy")
	}
}

// A discarded build can be followed by another build of the version already
// being served. New requests wait for it instead of using the retiring app.
func TestGateRebuildsServedVersion(t *testing.T) {
	t.Parallel()
	tree := &fakeTree{}
	gate := newDevGate(tree.read)
	settleEdit(t, gate, tree, 1, page("retiring"), "")
	earlier := gate.admit()
	tree.edit(2)
	gate.admit()
	files := tree.edit(1)
	gate.admit()
	gate.retire()
	held := gate.admit()
	if held.settled() || !earlier.settled() || earlier.app == nil {
		t.Fatal("a new request used the retiring app")
	}
	gate.settle(files, page("replacement"), "")
	if !held.settled() || serveLocal(t, gate, "GET").Body.String() != "replacement" {
		t.Fatal("the replacement did not answer")
	}
}

func TestProxyStoppedApp(t *testing.T) {
	t.Parallel()
	trust, err := newProxyTrust("")
	if err != nil {
		t.Fatal(err)
	}
	backend := httptest.NewServer(page("unused"))
	app := trust.app(backend.Listener.Addr().String())
	backend.Close()
	if w := serveLocal(t, app, "GET"); w.Code != http.StatusBadGateway || !strings.Contains(w.Body.String(), "app stopped") {
		t.Fatal(w.Code, w.Body.String())
	}
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	w := httptest.NewRecorder()
	app.ServeHTTP(w, httptest.NewRequestWithContext(ctx, "GET", "http://localhost:3000/", nil))
	if w.Body.Len() != 0 {
		t.Fatal("answered a browser that had left", w.Body.String())
	}
}

func TestFailureStatus(t *testing.T) {
	t.Parallel()
	crashed := func(worker bool, err error, output string) string {
		return crashText(childExit{err: err, worker: worker, output: &outputTail{text: []byte(output)}})
	}
	for failure, want := range map[string]string{
		"# demo\nmain.go:3: bad": "Build failed|# demo\nmain.go:3: bad||",
		crashed(false, errors.New("app: exit status 2"), "INFO panic: no\npanic: one\ntwo\n\ngoroutine 1 [running]:\nmain.main()"):                 "Panic|one\ntwo|goroutine 1 [running]:\nmain.main()|app",
		crashed(false, errors.New("app: exit status 1"), "a\nb\n"):                                                                                 "App stopped|The app stopped: exit status 1\n\na\nb||app",
		crashed(false, errors.New("app: exit status 1"), "panic: old\n\ngoroutine 1 [running]:\nx\n\x1b[31mred\x1b[0m\n"):                          "App stopped|The app stopped: exit status 1\n\npanic: old\n\ngoroutine 1 [running]:\nx\nred||app",
		crashed(false, errors.New("app: exit status 2"), "panic: old\n\ngoroutine 1 [running]:\nx\nfatal error: new\n\ngoroutine 2 [running]:\ny"): "Panic|new|goroutine 2 [running]:\ny|app",
		crashed(true, errors.New("worker: exit status 2"), "panic: one\n\ngoroutine 1 [running]:\nx"):                                              "Worker panic|one|goroutine 1 [running]:\nx|worker",
		crashed(true, errors.New("worker: exit status 1"), "a\n"):                                                                                  "Worker stopped|The worker stopped: exit status 1\n\na||worker",
		crashed(false, errors.New("app: signal: killed"), ""):                                                                                      "App stopped|The app stopped: signal: killed||app",
	} {
		b := failureStatus(failure)
		if got := fmt.Sprintf("%s|%s|%s|%s", b.Title, b.Detail, b.Stack, b.Stopped); got != want {
			t.Errorf("got %q, want %q", got, want)
		}
	}
	tail := &outputTail{}
	for range 3 {
		if _, err := tail.Write([]byte(strings.Repeat("x", 30<<10) + "end")); err != nil {
			t.Fatal(err)
		}
	}
	if got := tail.String(); len(got) != 64<<10 || !strings.HasSuffix(got, "end") {
		t.Error(len(got))
	}
}

// An app that stops must not take the public address with it.
func TestAppCrash(t *testing.T) {
	t.Parallel()
	for _, worker := range []string{"", "./jobs"} {
		t.Run("worker="+worker, func(t *testing.T) {
			t.Parallel()
			testAppCrash(t, worker)
		})
	}
}

func testAppCrash(t *testing.T, worker string) {
	app := proxyApp(t)
	if err := os.Mkdir(app.path("jobs"), 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(app.path("jobs/main.go"), []byte("package main\n\nimport (\n\t\"os\"\n\t\"os/signal\"\n)\n\nfunc main() {\n\tc := make(chan os.Signal, 1)\n\tsignal.Notify(c, os.Interrupt)\n\tf, _ := os.OpenFile(\"events\", os.O_APPEND|os.O_CREATE|os.O_WRONLY, 0600)\n\tf.WriteString(\"worker started\\n\")\n\t<-c\n\tf.WriteString(\"worker stopped\\n\")\n}\n"), 0600); err != nil {
		t.Fatal(err)
	}
	recording := strings.Replace(proxyFixture, "	http.HandleFunc(\"GET /\"", `	f, _ := os.OpenFile("events", os.O_APPEND|os.O_CREATE|os.O_WRONLY, 0600)
	f.WriteString("app " + ln.Addr().String() + "\n")
	http.HandleFunc("GET /"`, 1)
	if err := os.WriteFile(app.path("main.go"), []byte(recording), 0600); err != nil {
		t.Fatal(err)
	}
	// events returns the last app's address and how often each process ran.
	events := func() (addr string, apps, started, stopped int) {
		t.Helper()
		data, err := readSource(app.dir, "events")
		if err != nil {
			t.Fatal(err)
		}
		for line := range strings.Lines(string(data)) {
			switch line = strings.TrimSpace(line); line {
			case "worker started":
				started++
			case "worker stopped":
				stopped++
			default:
				addr = strings.TrimPrefix(line, "app ")
				apps++
			}
		}
		return addr, apps, started, stopped
	}
	ctx, cancel := context.WithTimeout(t.Context(), time.Minute)
	defer cancel()
	gate := newDevGate(app.serverSources)
	gate.source = newAppSource(app.dir, func(string) string { return "" })
	front := httptest.NewServer(gate)
	defer front.Close()
	done := make(chan error, 1)
	go func() { done <- app.watchBuilds(ctx, t.TempDir(), worker, gate) }()
	get := func() (int, string) {
		t.Helper()
		r, err := http.NewRequestWithContext(ctx, http.MethodGet, front.URL, nil)
		if err != nil {
			t.Fatal(err)
		}
		r.Header.Set("Accept", "text/html")
		resp, err := front.Client().Do(r)
		if err != nil {
			t.Fatal(err)
		}
		body, err := io.ReadAll(resp.Body)
		if closeErr := resp.Body.Close(); err != nil || closeErr != nil {
			t.Fatal(err, closeErr)
		}
		return resp.StatusCode, string(body)
	}
	if status, body := get(); status != 200 {
		t.Fatal(status, body)
	}
	type crash struct{ file, code, title, want, next string }
	crashes := []crash{
		{"main.go", `panic("two routes match")`, "<title>Panic: two routes match</title>", "main.main", "The app stopped. Save a Go file to start it again."},
		{"main.go", `println("no such database"); os.Exit(3)`, "<title>App stopped", "no such database", "The app stopped. Save a Go file to start it again."},
	}
	if worker != "" {
		const next = "The worker stopped, so Grail stopped the app too. Save a Go file to start both again."
		crashes = append(crashes,
			crash{"jobs/main.go", `panic("bad queue")`, "<title>Worker panic: bad queue</title>", "jobs/main.go", next},
			crash{"jobs/main.go", `println("no such queue"); os.Exit(3)`, "<title>Worker stopped", "no such queue", next},
		)
	}
	for _, crash := range crashes {
		good, err := readSource(app.dir, crash.file)
		if err != nil {
			t.Fatal(err)
		}
		text := strings.Replace(string(good), "func main() {\n", "func main() {\n\tif len(os.Args) > 0 { "+crash.code+" }\n", 1)
		if text == string(good) {
			t.Fatal("the fixture changed")
		}
		if err := os.WriteFile(app.path(crash.file), []byte(text), 0600); err != nil {
			t.Fatal(err)
		}
		// A worker can fail just after the app starts to answer.
		var status int
		var body string
		for status != 503 && ctx.Err() == nil {
			if status, body = get(); status != 503 {
				time.Sleep(10 * time.Millisecond)
			}
		}
		for _, want := range []string{crash.title, crash.want, crash.next} {
			if !strings.Contains(body, want) {
				t.Errorf("%d: missing %q in %s", status, want, body)
			}
		}
		addr, apps, started, stopped := events()
		for ctx.Err() == nil {
			// The page can appear while the other process is stopping.
			conn, err := new(net.Dialer).DialContext(ctx, "tcp", addr)
			if err != nil && started == stopped {
				break
			}
			if err == nil {
				_ = conn.Close()
			}
			time.Sleep(10 * time.Millisecond)
			addr, apps, started, stopped = events()
		}
		if err := os.WriteFile(app.path(crash.file), good, 0600); err != nil {
			t.Fatal(err)
		}
		if status, body = get(); status != 200 {
			t.Fatal("did not recover", status, body)
		}
		for wantWorkers := started + min(len(worker), 1); ; time.Sleep(10 * time.Millisecond) {
			if _, nowApps, nowStarted, _ := events(); nowApps == apps+1 && nowStarted == wantWorkers {
				break
			}
			if ctx.Err() != nil {
				t.Fatal("did not start both again")
			}
		}
	}
	cancel()
	if err := <-done; err != nil {
		t.Error(err)
	}
}

func TestCrashKeepsNewerFailure(t *testing.T) {
	t.Parallel()
	tree := &fakeTree{}
	gate := newDevGate(tree.read)
	files := tree.edit(1)
	held := gate.admit()
	starting := startup{gate: gate, failure: "does not build"}
	starting.crash(files, "an older app stopped")
	if !held.settled() || held.failure != "does not build" {
		t.Error(held.failure)
	}
}

type frozen struct{ release chan struct{} }

func (f frozen) Write(p []byte) (int, error) {
	<-f.release
	return len(p), nil
}

func TestFrozenTerminal(t *testing.T) {
	t.Parallel()
	exe, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	terminal := frozen{make(chan struct{})}
	defer close(terminal.release)
	cmd := exec.CommandContext(t.Context(), exe, "-not-a-flag") // #nosec G204 -- This test binary.
	cmd.Stderr = terminal
	tail := &outputTail{}
	finish := tail.follow(cmd)
	runErr := cmd.Run()
	finish()
	if exit, ok := errors.AsType[*exec.ExitError](runErr); !ok || exit.ExitCode() != 2 || !strings.Contains(tail.String(), "not-a-flag") {
		t.Error(runErr, tail.String())
	}
}

// The peer's result can arrive before the one that explains the failure.
func TestCrashBlamesFirstExit(t *testing.T) {
	t.Parallel()
	for _, worker := range []bool{false, true} {
		tree := &fakeTree{}
		gate := newDevGate(tree.read)
		files := tree.edit(1)
		held := gate.admit()
		done := make(chan childExit, 1)
		done <- childExit{err: errors.New("exit status 7"), output: &outputTail{text: []byte("cause")}, first: true, worker: worker}
		current := serverBuild{processes: make([]*exec.Cmd, 2), done: done}
		starting := startup{gate: gate, ready: "address"}
		waiting, err := starting.collect(t.Context(), &current, files, childExit{err: errors.New("interrupted"), output: &outputTail{text: []byte("effect")}, worker: !worker})
		if !waiting || err != nil || current.done != nil || !held.settled() {
			t.Fatal(waiting, err)
		}
		if got := failureStatus(held.failure); !strings.Contains(got.Detail, "cause") || (got.Stopped == "worker") != worker {
			t.Errorf("%+v", got)
		}
	}
}

func TestGateRetiresStoppedApp(t *testing.T) {
	t.Parallel()
	tree := &fakeTree{}
	gate := newDevGate(tree.read)
	settleEdit(t, gate, tree, 1, page("running"), "")
	files, err := gate.scan()
	if err != nil {
		t.Fatal(err)
	}
	gate.retireApp()
	held := gate.admit()
	if held.settled() {
		t.Fatal("sent a request to a stopped app")
	}
	gate.settle(files, nil, "why")
	if held.failure != "why" {
		t.Error(held.failure)
	}
	gate.retireApp()
	if again := gate.admit(); !again.settled() || again.failure != "why" {
		t.Error("hid the failure")
	}
	// The app reports its address, but its worker has already failed.
	ready := filepath.Join(t.TempDir(), "address")
	if err := os.WriteFile(ready, []byte("127.0.0.1:1"), 0600); err != nil {
		t.Fatal(err)
	}
	files = tree.edit(2)
	held = gate.admit()
	starting := startup{gate: gate, ready: ready, exited: new(atomic.Bool)}
	starting.exited.Store(true)
	if starting.publish(files); held.settled() {
		t.Error("published a stopped app")
	}
}
