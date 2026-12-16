package main

import (
	"bufio"
	"context"
	"io"
	"io/fs"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/mbriggs/grail/migrate"
)

// Exercise the actual signal handler and development view loader. Only the
// child process sees the temporary templates and receives SIGTERM.
func TestServerLifecycle(t *testing.T) {
	if os.Getenv("GRAIL_ONCE_SERVER_CHILD") == "1" {
		main()
		return
	}
	dir := t.TempDir()
	for _, path := range []string{"db/migrate", "web/templates"} {
		if err := os.CopyFS(filepath.Join(dir, path), os.DirFS(path)); err != nil {
			t.Fatal(err)
		}
	}
	db := filepath.Join(dir, "test.sqlite3")
	runner := migrate.Runner{SQLitePath: db, Sources: []fs.FS{os.DirFS("db/migrate")}}
	if err := runner.Migrate(t.Context()); err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(t.Context(), 30*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, os.Args[0], "-test.run=^TestServerLifecycle$")
	cmd.Dir = dir
	cmd.Env = append(os.Environ(), "GRAIL_ONCE_SERVER_CHILD=1", "GRAIL_SQLITE_PATH="+db, "GRAIL_ADDR=127.0.0.1:0", "GRAIL_TRUSTED_PROXIES=", "GRAIL_RELOAD_VIEWS=1", "RESET_KEY=")
	stderr, err := cmd.StderrPipe()
	if err != nil {
		t.Fatal(err)
	}
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	defer func() {
		if t.Failed() {
			cancel()
		}
		if err := cmd.Wait(); err != nil {
			t.Error(err)
		}
	}()
	logs := bufio.NewScanner(stderr)
	if !logs.Scan() {
		t.Fatal("server did not start", logs.Err())
	}
	_, addr, ok := strings.Cut(logs.Text(), "listening addr=")
	if !ok {
		t.Fatal(logs.Text())
	}
	get := func(path string) string {
		t.Helper()
		req, err := http.NewRequestWithContext(ctx, "GET", "http://"+addr+path, nil)
		if err != nil {
			t.Fatal(err)
		}
		res, err := http.DefaultClient.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		defer res.Body.Close()
		body, err := io.ReadAll(res.Body)
		if res.StatusCode != 200 || err != nil {
			t.Fatal(res.Status, err)
		}
		return string(body)
	}
	get("/up")
	original := get("/first_run")
	if !strings.Contains(original, "Set up Campfire") {
		t.Fatal("missing signup")
	}
	edit := func(text string) {
		if err := os.WriteFile(filepath.Join(dir, "web/templates/registration/show.html.grail"), []byte(text), 0600); err != nil {
			t.Fatal(err)
		}
	}
	edit("broken {{ data.Missing }}")
	if !strings.Contains(get("/first_run"), "Add your avatar") || !logs.Scan() || !strings.Contains(logs.Text(), "view reload:") {
		t.Fatal("missing fallback or diagnostic", logs.Text())
	}
	edit("<p>recovered</p>")
	if !strings.Contains(get("/first_run"), "<p>recovered</p>") {
		t.Fatal("did not reload repaired template")
	}
	if err := cmd.Process.Signal(syscall.SIGTERM); err != nil {
		t.Fatal(err)
	}
	for logs.Scan() {
		t.Log(logs.Text())
	}
	if err := logs.Err(); err != nil {
		t.Fatal(err)
	}
}
