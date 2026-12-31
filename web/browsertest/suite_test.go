//go:build unix

package browsertest

import (
	"context"
	"encoding/json/v2"
	"errors"
	"flag"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"syscall"
	"testing"
	"time"
)

// The application's web and worker. The web says what it was given.
const shopSource = `package main

import (
	"encoding/json"
	"net"
	"net/http"
	"os"
	"os/signal"
	"syscall"
	"time"
)

func main() {
	if os.Getenv("REFUSE") != "" {
		println("no such table: products")
		os.Exit(3)
	}
	mux := http.NewServeMux()
	mux.HandleFunc("/up", func(http.ResponseWriter, *http.Request) {})
	mux.HandleFunc("/die", func(http.ResponseWriter, *http.Request) { println("out of mugs"); os.Exit(4) })
	mux.HandleFunc("/about", func(w http.ResponseWriter, _ *http.Request) {
		for { // The worker may still be starting.
			if _, err := os.Stat(os.Getenv("WORKER_FILE")); err == nil {
				break
			}
			time.Sleep(5 * time.Millisecond)
		}
		dir, _ := os.Getwd()
		json.NewEncoder(w).Encode(map[string]any{"env": os.Environ(), "pid": os.Getpid(), "dir": dir})
	})
	listener, err := net.Listen("tcp", os.Getenv("GRAIL_ADDR"))
	if err != nil {
		println(err.Error())
		os.Exit(5)
	}
	wait := make(chan os.Signal, 1)
	signal.Notify(wait, os.Interrupt, syscall.SIGTERM)
	ready := os.Getenv("GRAIL_READY_FILE")
	os.WriteFile(ready+".tmp", []byte(listener.Addr().String()), 0600)
	os.Rename(ready+".tmp", ready)
	go http.Serve(listener, mux)
	<-wait
	if os.Getenv("FAIL_LATE") != "" {
		println("lost the last order")
		os.Exit(6)
	}
}
`

const workerSource = `package main

import (
	"os"
	"os/signal"
	"strconv"
)

func main() {
	wait := make(chan os.Signal, 1)
	signal.Notify(wait, os.Interrupt)
	file := os.Getenv("WORKER_FILE")
	os.WriteFile(file+".tmp", []byte(strconv.Itoa(os.Getpid())), 0600)
	os.Rename(file+".tmp", file)
	<-wait
}
`

// Playwright's part. The first argument says what happens.
const runnerSource = `
const {startApp} = await import(process.env.GRAIL_BROWSER_MODULE)
const about = async app => (await fetch(app.url + "/about")).json()
const [, , , story] = process.argv
if (!story) {
  const app = await startApp("a buyer looks around")
  await about(app)
  await app.stop()
} else if (story === "two") {
  const apps = await Promise.all([startApp(), startApp()])
  console.log("RESULT " + JSON.stringify(await Promise.all(apps.map(async app => ({...app, ...await about(app)})))))
  await Promise.all(apps.map(app => app.stop()))
} else if (["refuses", "setup", "taken", "moved"].includes(story)) {
  await startApp("a buyer pays").catch(error => console.log("REFUSED " + error.message))
} else {
  const app = await startApp()
  console.log("RESULT " + JSON.stringify([{...app, ...await about(app)}]))
  if (story === "crash") process.exit(1)
  if (story === "dies") {
    const {pid} = await about(app)
    await fetch(app.url + "/die").catch(() => {})
    // Until the suite has collected the process, it can't tell a crash from a stop.
    for (let gone = false; !gone; await new Promise(done => setTimeout(done, 5))) {
      try { process.kill(pid, 0) } catch { gone = true }
    }
    await app.stop().catch(error => console.log("STOPPED " + error.message))
  }
  if (story === "late") await app.stop().catch(error => console.log("STOPPED " + error.message))
  if (story === "waits") {
    const {spawn} = await import("node:child_process")
    const child = spawn("sleep", ["60"])
    console.log("CHILD " + child.pid)
    process.on("SIGINT", () => process.exit(1))
  }
}
`

// TestShop is the application's own test. TestSuite runs it in another process.
func TestShop(t *testing.T) {
	if os.Getenv("SHOP_FILES") == "" {
		return
	}
	suite := New(t)
	suite.Playwright = os.Getenv("SHOP_PLAYWRIGHT")
	suite.Run(func(t *testing.T, url string) App {
		story := flag.Arg(0)
		port := url[strings.LastIndex(url, ":"):]
		if story == "setup" {
			t.Fatal("the seeds are wrong")
		}
		worker := filepath.Join(t.TempDir(), "worker")
		t.Cleanup(func() { // The database would go here.
			if _, err := http.Get("http://127.0.0.1" + port + "/up"); err == nil && story != "taken" { //nolint:noctx,bodyclose // It has to fail.
				t.Error("the web outlived its database")
			}
			pid, err := os.ReadFile(worker) //nolint:gosec // This test's own file.
			if err == nil {
				err = os.WriteFile(filepath.Join(os.Getenv("SHOP_FILES"), "worker-"+string(pid)), nil, 0600) //nolint:gosec // This test's own folder.
			}
			if err != nil && !slices.Contains([]string{"refuses", "taken", "moved"}, story) {
				t.Error(err)
			}
		})
		env := map[string]string{"ORIGIN": url, "WORKER_FILE": worker}
		switch story {
		case "refuses":
			env["REFUSE"] = "1"
		case "moved":
			env["GRAIL_ADDR"] = "127.0.0.1:0"
		case "late":
			env["FAIL_LATE"] = "1"
		case "taken": // Another program got the address first, and answers too.
			listener, err := new(net.ListenConfig).Listen(t.Context(), "tcp", "127.0.0.1"+port)
			if err != nil {
				t.Fatal(err)
			}
			other := &httptest.Server{Listener: listener, Config: &http.Server{ReadHeaderTimeout: time.Second}}
			other.Start()
			t.Cleanup(other.Close)
		}
		return App{Worker: "./cmd/worker", Env: env, Values: map[string]string{"session": "abc"}}
	})
}

type ranApp struct {
	URL, Mail, Dir string
	Logs, Env      []string
	Values         map[string]string
	Pid            int
}

// writeShop makes an application with a pretend Playwright.
func writeShop(t *testing.T) string {
	t.Helper()
	if _, err := exec.LookPath("node"); err != nil {
		t.Skip("needs Node")
	}
	dir := t.TempDir()
	for path, text := range map[string]string{
		"go.mod": "module example.com/shop\n\ngo 1.27\n", "main.go": shopSource, "cmd/worker/main.go": workerSource,
		"browser/doc.go": "package browser\n", "playwright/cli.js": runnerSource, "playwright/package.json": `{"type":"module"}`,
	} {
		path = filepath.Join(dir, path)
		if err := errors.Join(os.MkdirAll(filepath.Dir(path), 0700), os.WriteFile(path, []byte(text), 0600)); err != nil {
			t.Fatal(err)
		}
	}
	return dir
}

// shop runs TestShop in a new application.
func shop(t *testing.T, story, interruptAfter string) (string, []ranApp, error) {
	t.Helper()
	dir := writeShop(t)
	files := t.TempDir()
	program, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(t.Context(), time.Minute)
	defer cancel()
	cmd := exec.CommandContext(ctx, program, "-test.run=^TestShop$", "--", story) //nolint:gosec // This test.
	cmd.Dir = filepath.Join(dir, "browser")
	cmd.Env = append(os.Environ(), launched+"=1", "SHOP_FILES="+files, "SHOP_PLAYWRIGHT="+filepath.Join(dir, "playwright"),
		"DATABASE_URL=postgres://developer", "GOWORK=off", "GOFLAGS=")
	out := &watched{want: interruptAfter, seen: func() { interrupt(cmd) }}
	cmd.Stdout, cmd.Stderr = out, out
	err = cmd.Run()
	var ran []ranApp
	for line := range strings.Lines(out.String()) {
		if data, ok := strings.CutPrefix(line, "RESULT "); ok {
			if jsonErr := json.Unmarshal([]byte(data), &ran, json.MatchCaseInsensitiveNames(true)); jsonErr != nil {
				t.Fatal(jsonErr)
			}
		}
	}
	for _, app := range ran {
		alive(t, app.Pid)
	}
	workers, globErr := filepath.Glob(filepath.Join(files, "worker-*"))
	if globErr != nil || len(workers) != len(ran) {
		t.Errorf("%s: %d workers for %d apps %v\n%s", story, len(workers), len(ran), globErr, out)
	}
	for _, path := range workers {
		pid, _ := strconv.Atoi(strings.TrimPrefix(filepath.Base(path), "worker-"))
		alive(t, pid)
	}
	return out.String(), ran, err
}

func alive(t *testing.T, pid int) {
	t.Helper()
	if pid <= 0 || syscall.Kill(pid, 0) == nil {
		t.Errorf("process %d still runs", pid)
	}
}

// watched keeps the output, and calls seen once it has the wanted text.
type watched struct {
	seen func()
	want string
	strings.Builder
}

func (w *watched) Write(p []byte) (int, error) {
	n, err := w.Builder.Write(p)
	if w.want != "" && strings.Contains(w.String(), w.want) {
		w.want = ""
		w.seen()
	}
	return n, err
}

// This one runs here, so that its code counts as tested.
func TestSuiteInProcess(t *testing.T) {
	dir := writeShop(t)
	files := t.TempDir()
	for name, value := range map[string]string{launched: "1", "SHOP_FILES": files, "SHOP_PLAYWRIGHT": filepath.Join(dir, "playwright"), "GOWORK": "off", "GOFLAGS": ""} {
		t.Setenv(name, value)
	}
	t.Chdir(filepath.Join(dir, "browser"))
	TestShop(t)
	if workers, err := filepath.Glob(filepath.Join(files, "worker-*")); err != nil || len(workers) != 1 {
		t.Error("the application never ran", workers, err)
	}
}

func TestSuite(t *testing.T) {
	t.Parallel()
	out, ran, err := shop(t, "two", "")
	if err != nil || len(ran) != 2 {
		t.Fatalf("%v\n%s", err, out)
	}
	if ran[0].URL == ran[1].URL || ran[0].Mail == ran[1].Mail || ran[0].Dir == ran[1].Dir {
		t.Error("the apps share something", ran)
	}
	for _, app := range ran {
		env := strings.Join(app.Env, "\n") + "\n"
		for _, name := range []string{"PATH=", "HOME=", "TMPDIR=", "SECRET_KEY_BASE=", "ORIGIN=" + app.URL + "\n", "MAIL_OUTBOX=" + app.Mail + "\n"} {
			if !strings.Contains(env, name) {
				t.Errorf("no %s in %s", name, env)
			}
		}
		if strings.Contains(env, "developer") || strings.Contains(env, os.Getenv("HOME")+"\n") || app.Values["session"] != "abc" || len(app.Logs) != 2 {
			t.Error(env, app)
		}
	}
}

func TestSuiteProblems(t *testing.T) {
	t.Parallel()
	for story, want := range map[string][]string{
		"crash":   {"playwright: exit status 1"},
		"setup":   {"REFUSED the application didn't start", "the seeds are wrong", "TestShop/a_buyer_pays"},
		"refuses": {"REFUSED the application didn't start", "exit status 3", "no such table: products"},
		"dies":    {"STOPPED the application failed", "web.log stopped by itself", "out of mugs"},
		"late":    {"STOPPED the application failed", "web.log failed while stopping: exit status 6", "lost the last order"},
		"taken":   {"REFUSED the application didn't start", "address already in use"},
		"moved":   {"REFUSED the application didn't start", "Leave GRAIL_ADDR to the suite"},
		"waits":   {"playwright: interrupted"},
	} {
		t.Run(story, func(t *testing.T) {
			t.Parallel()
			after := ""
			if story == "waits" {
				after = "CHILD "
			}
			out, _, err := shop(t, story, after)
			if err == nil {
				t.Error("passed")
			}
			if _, child, ok := strings.Cut(out, "CHILD "); ok {
				child, _, _ = strings.Cut(child, "\n")
				pid, _ := strconv.Atoi(child)
				alive(t, pid)
			}
			for _, text := range want {
				if !strings.Contains(out, text) {
					t.Errorf("no %q in\n%s", text, out)
				}
			}
		})
	}
}
