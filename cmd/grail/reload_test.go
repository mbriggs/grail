//go:build unix

package main

import (
	"bufio"
	"context"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestDevelopmentReload(t *testing.T) {
	if os.Getenv("GRAIL_RELOAD_FIXTURE") == "1" {
		os.Args = []string{"grail", "server", "--worker", "./jobs"}
		main()
		os.Exit(0)
	}
	dir := t.TempDir()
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
	write("main.go", serverFixture)
	write("jobs/main.go", serverFixture)
	ctx, cancel := context.WithTimeout(t.Context(), 40*time.Second)
	defer cancel()
	//nolint:gosec // Relaunch this test binary with a fixed test selector.
	cmd := exec.CommandContext(ctx, os.Args[0], "-test.run=^TestDevelopmentReload$")
	cmd.Dir = dir
	cmd.Env = append(os.Environ(), "GRAIL_RELOAD_FIXTURE=1", "GRAIL_ENV=development", "GOWORK=off", "GRAIL_ADDR=")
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
