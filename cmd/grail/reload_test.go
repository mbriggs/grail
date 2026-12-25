//go:build unix

package main

import (
	"bufio"
	"context"
	"database/sql"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/mbriggs/grail/internal/testcases"
)

// Pages reload their own templates. A mailer or component embeds its templates.
func TestTemplateSources(t *testing.T) {
	t.Parallel()
	c := cli{dir: t.TempDir()}
	want := map[string]bool{"web/views/products/show.html.grail": false, "ui/toolbar.html.grail": true, "domain/mailer/reset.text.grail": true, "ui/.toolbar.html.grail": false}
	for name := range want {
		path := filepath.Join(c.dir, filepath.FromSlash(name))
		if err := os.MkdirAll(filepath.Dir(path), 0700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, nil, 0600); err != nil {
			t.Fatal(err)
		}
	}
	files, err := c.serverSources()
	if err != nil {
		t.Fatal(err)
	}
	for name, rebuild := range want {
		if _, got := files[filepath.Join(c.dir, filepath.FromSlash(name))]; got != rebuild {
			t.Errorf("%s starts a build: %t", name, got)
		}
	}
}

func TestDevelopmentReload(t *testing.T) {
	if os.Getenv("GRAIL_RELOAD_FIXTURE") == "1" {
		os.Args = []string{"grail", "server", "--debug-errors", "--worker", "./jobs"}
		main()
		os.Exit(0)
	}
	app, query, read := queryApp(t)
	dir := app.dir
	db, openErr := sql.Open("sqlite", app.path("shop.db"))
	if openErr != nil {
		t.Fatal(openErr)
	}
	_, createErr := db.ExecContext(t.Context(), "CREATE TABLE items(id INTEGER PRIMARY KEY, name TEXT NOT NULL)")
	if err := db.Close(); err != nil || createErr != nil {
		t.Fatal(createErr, err)
	}
	query("-- name: lookupLabel :one\nSELECT missing_name FROM items")
	write := func(path, src string) {
		t.Helper()
		if err := os.WriteFile(filepath.Join(dir, path), []byte(src), 0600); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.Mkdir(filepath.Join(dir, "jobs"), 0700); err != nil {
		t.Fatal(err)
	}
	write("go.mod", "module demo\n")
	write("main.go", serverFixture+"\nvar _ = missingVariable\n")
	write("jobs/main.go", serverFixture)
	ctx, cancel := context.WithTimeout(t.Context(), 40*time.Second)
	defer cancel()
	for env, args := range map[string][]string{"production": nil, "development": {"--no-reload"}} {
		app.env = map[string]string{"GRAIL_ENV": env, "GOWORK": "off", "GRAIL_ADDR": ""}
		failure := app.server(ctx, args)
		if _, ok := errors.AsType[*exec.ExitError](failure); !ok {
			t.Fatalf("%s %v: expected a compiler failure, got %v", env, args, failure)
		}
	}
	cmd := testcases.Reexec(ctx, "-test.run=^TestDevelopmentReload$")
	cmd.Dir = dir
	cmd.Env = append(os.Environ(), "GRAIL_RELOAD_FIXTURE=1", "GRAIL_ENV=", "GOWORK=off", "GRAIL_ADDR=127.0.0.1:0", "DATABASE_URL=", "GRAIL_SQLITE_PATH=shop.db")
	out, err := cmd.StdoutPipe()
	if err != nil {
		t.Fatal(err)
	}
	cmd.Stderr = cmd.Stdout
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	defer func() {
		if cmd.ProcessState == nil {
			_ = cmd.Process.Signal(os.Interrupt)
			_ = cmd.Wait()
		}
	}()
	stop := context.AfterFunc(ctx, func() { _ = out.Close() })
	defer stop()
	lines := bufio.NewScanner(out)
	next := func() string {
		t.Helper()
		if !lines.Scan() {
			t.Fatalf("server stopped: %v, %v", lines.Err(), ctx.Err())
		}
		return lines.Text()
	}
	ready := func() map[string]int {
		t.Helper()
		pids := map[string]int{}
		for len(pids) < 2 {
			line := next()
			var role string
			var pid, group int
			if _, err := fmt.Sscan(line, &role, &pid, &group); err != nil || pid != group || pid < 2 {
				t.Fatalf("unexpected process event %q", line)
			}
			pids[role] = pid
		}
		return pids
	}
	// Start on two broken files. The same CLI must watch the repair without
	// starting either child or claiming a previous build is still serving.
	waitForRepair := func(detail string) {
		t.Helper()
		var output strings.Builder
		for {
			line := next()
			output.WriteString(line + "\n")
			if strings.HasPrefix(line, "app ") || strings.HasPrefix(line, "worker ") || strings.Contains(line, "keeping previous") {
				t.Fatal(output.String())
			}
			if strings.Contains(line, "waiting for a source edit") {
				if !strings.Contains(output.String(), detail) {
					t.Fatalf("missing %q in %s", detail, output.String())
				}
				return
			}
		}
	}
	waitForRepair("missing_name")
	query("-- name: lookupLabel :one\nSELECT name FROM items")
	waitForRepair("missingVariable")
	if !strings.Contains(read(), "func lookupLabel(") {
		t.Fatal("SQL repair did not regenerate the query")
	}
	// The old app exits unsuccessfully while draining for its replacement.
	write("main.go", strings.Replace(serverFixture, `fmt.Println(name, "drained")`, `fmt.Println(name, "drained")
		os.Exit(7)`, 1))
	before := ready()
	write("main.go", "package main\nfunc main(\n")
	for {
		line := next()
		if strings.Contains(line, "drained") {
			t.Fatal("stopped a healthy process for a bad edit")
		}
		if strings.Contains(line, "keeping previous") {
			break
		}
	}
	write("main.go", serverFixture+"\n// repaired\n")
	drained := map[string]bool{}
	for len(drained) < 2 {
		line := next()
		if !strings.HasSuffix(line, " drained") {
			t.Fatal(line)
		}
		drained[line] = true
	}
	if line := next(); !strings.Contains(line, "previous server exited: app: exit status 7") {
		t.Fatal(line)
	}
	after := ready()
	for _, role := range []string{"app", "worker"} {
		if !drained[role+" drained"] || before[role] == after[role] {
			t.Fatalf("%s failed to restart: %v %v", role, before, after)
		}
	}
	if err := cmd.Process.Signal(os.Interrupt); err != nil {
		t.Fatal(err)
	}
	for lines.Scan() {
	}
	if err := cmd.Wait(); err != nil {
		t.Fatal(err)
	}
}
