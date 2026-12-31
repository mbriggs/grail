//go:build unix

package main

import (
	"bufio"
	"bytes"
	"context"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/mbriggs/grail/internal/testcases"
)

// Use the same executable for both roles. The test controls the order
// of exits only after both signal handlers have reported readiness.
const serverFixture = `package main

import (
	"fmt"
	"os"
	"os/signal"
	"path/filepath"
	"syscall"
)

func main() {
	debug := os.Getenv("GRAIL_DEBUG_ERRORS")
	if os.Getenv("GRAIL_RELOAD_FIXTURE") == "1" {
		if os.Getenv("GRAIL_ENV") != "development" || debug != "1" { panic("missing development diagnostics") }
	} else if debug != "" {
		panic("inherited debug configuration")
	}
	name := filepath.Base(os.Args[0])
	signals := make(chan os.Signal, 2)
	signal.Notify(signals, os.Interrupt, syscall.SIGTERM, syscall.SIGUSR1)
	fmt.Println(name, os.Getpid(), syscall.Getpgrp())
	switch <-signals {
	case syscall.SIGUSR1:
		if name == "worker" { os.Exit(7) }
	case os.Interrupt:
		fmt.Println(name, "drained")
	default:
		os.Exit(8)
	}
}
`

func TestServerGroup(t *testing.T) {
	if os.Getenv("GRAIL_TEST_SERVER_GROUP") == "1" {
		os.Args = []string{"grail", "server", "--worker", "./jobs"}
		if os.Getenv("GRAIL_TEST_NO_RELOAD") == "1" {
			os.Args = append(os.Args, "--no-reload")
		}
		main()
		os.Exit(0)
	}
	production := cli{dir: t.TempDir(), env: map[string]string{"GRAIL_ENV": "production", "GRAIL_ADDR": ""}}
	if err := production.server(t.Context(), []string{"--debug-errors"}); err == nil || !strings.Contains(err.Error(), "requires development") {
		t.Fatal("production permitted debug errors", err)
	}
	dir := t.TempDir()
	if err := os.Mkdir(filepath.Join(dir, "jobs"), 0700); err != nil {
		t.Fatal(err)
	}
	for path, data := range map[string]string{"go.mod": "module demo\n", "main.go": serverFixture, "jobs/main.go": serverFixture} {
		if err := os.WriteFile(filepath.Join(dir, path), []byte(data), 0600); err != nil {
			t.Fatal(err)
		}
	}
	t.Run("worker failure", func(t *testing.T) {
		worker := filepath.Join(dir, "jobs/main.go")
		if err := os.WriteFile(worker, []byte(`package main; import "os"; func main(){os.Exit(7)}`), 0600); err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() {
			if err := os.WriteFile(worker, []byte(serverFixture), 0600); err != nil {
				t.Error(err)
			}
		})
		ctx, cancel := context.WithTimeout(t.Context(), 30*time.Second)
		defer cancel()
		app := cli{dir: dir, env: map[string]string{"GOWORK": "off", "GRAIL_ADDR": "127.0.0.1:0"}}
		if err := app.server(ctx, []string{"--no-reload", "--worker", "./jobs"}); err == nil || !strings.Contains(err.Error(), "worker: exit status 7") || ctx.Err() != nil {
			t.Fatal(err)
		}
	})
	t.Run("library", func(t *testing.T) {
		if err := os.WriteFile(filepath.Join(dir, "jobs/main.go"), []byte("package jobs"), 0600); err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() {
			if err := os.WriteFile(filepath.Join(dir, "jobs/main.go"), []byte(serverFixture), 0600); err != nil {
				t.Fatal(err)
			}
		})
		ctx, cancel := context.WithTimeout(t.Context(), 30*time.Second)
		defer cancel()
		app := cli{dir: dir, env: map[string]string{"GOWORK": "off", "GRAIL_ADDR": "127.0.0.1:0"}}
		if err := app.server(ctx, []string{"--worker", "./jobs"}); err == nil || !strings.Contains(err.Error(), "executable package") {
			t.Fatalf("accepted library: %v", err)
		}
	})
	for _, mode := range []string{"terminate", "terminal", "hangup", "app", "worker", "ignored"} {
		t.Run(mode, func(t *testing.T) { checkServerGroup(t, dir, mode) })
	}
	// Include the Go tool process that receives Ctrl-C with the CLI.
	t.Run("launcher", func(t *testing.T) {
		root, err := filepath.Abs("../..")
		if err != nil {
			t.Fatal(err)
		}
		writeTestModule(t, dir, "example.com/server", root)
		if err := os.CopyFS(filepath.Join(dir, "bin"), os.DirFS("../../examples/campfire/bin")); err != nil {
			t.Fatal(err)
		}
		checkServerGroup(t, dir, "launcher")
	})
}

func checkServerGroup(t *testing.T, dir, mode string) {
	t.Helper()
	ctx, cancel := context.WithTimeout(t.Context(), 60*time.Second)
	defer cancel()
	const run = "-test.run=^TestServerGroup$"
	var cmd *exec.Cmd
	switch mode {
	case "launcher":
		cmd = testcases.GrailCommand(ctx, "server", "--worker", "./jobs")
	case "ignored":
		exe, err := os.Executable()
		if err != nil {
			t.Fatal(err)
		}
		// #nosec G204 -- The script is fixed. Only this test binary is passed as an argument.
		cmd = exec.CommandContext(ctx, "sh", "-c", `trap '' CHLD; exec "$@"`, "sh", exe, run)
	default:
		cmd = testcases.Reexec(ctx, run)
	}
	cmd.Dir = dir
	cmd.Env = append(os.Environ(), "GRAIL_TEST_SERVER_GROUP=1", "GRAIL_DEBUG_ERRORS=1", "GOWORK=off", "GRAIL_ADDR=127.0.0.1:0")
	if mode == "worker" || mode == "ignored" {
		// While reloading, a failed worker waits for an edit instead.
		cmd.Env = append(cmd.Env, "GRAIL_TEST_NO_RELOAD=1")
	}
	cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
	var stderr bytes.Buffer
	cmd.Stderr = &stderr
	out, err := cmd.StdoutPipe()
	if err != nil {
		t.Fatal(err)
	}
	stop := context.AfterFunc(ctx, func() { testcases.Close(t, out) })
	defer stop()
	if startErr := cmd.Start(); startErr != nil {
		t.Fatal(startErr)
	}
	children := map[string]int{}
	defer func() {
		if cmd.ProcessState == nil {
			// On an early assertion failure any of these processes may already be gone.
			for _, pid := range children {
				_ = syscall.Kill(pid, syscall.SIGKILL)
			}
			_ = cmd.Process.Kill()
			_ = cmd.Wait()
		}
	}()
	lines := bufio.NewScanner(out)
	for len(children) < 2 {
		if !lines.Scan() {
			t.Fatal("server stopped before readiness", lines.Err())
		}
		var role string
		var pid, group int
		if _, sscanErr := fmt.Sscan(lines.Text(), &role, &pid, &group); sscanErr != nil || pid <= 1 || (role != "app" && role != "worker") {
			t.Fatal(lines.Text())
		}
		children[role] = pid
		if pid != group {
			t.Errorf("%s did not isolate terminal signals", role)
		}
	}
	want := map[string]bool{"app drained": true, "worker drained": true}
	switch mode {
	case "terminal", "launcher":
		err = syscall.Kill(-cmd.Process.Pid, syscall.SIGINT)
	case "hangup":
		err = syscall.Kill(-cmd.Process.Pid, syscall.SIGHUP)
	case "terminate":
		err = cmd.Process.Signal(syscall.SIGTERM)
	default:
		if mode == "ignored" {
			mode = "worker"
		}
		err = syscall.Kill(children[mode], syscall.SIGUSR1)
		delete(want, mode+" drained")
	}
	if err != nil {
		t.Fatal(err)
	}
	for lines.Scan() {
		if !want[lines.Text()] {
			t.Errorf("unexpected event %q", lines.Text())
		}
		delete(want, lines.Text())
	}
	err = cmd.Wait()
	if lines.Err() != nil || len(want) != 0 || (err != nil) != (mode == "worker") || mode == "worker" && !strings.Contains(stderr.String(), "worker: exit status 7") {
		t.Fatalf("missing %v, read %v, exit %v: %s", want, lines.Err(), err, stderr.String())
	}
}
