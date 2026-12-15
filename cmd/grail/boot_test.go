package main

import (
	"bytes"
	"context"
	"errors"
	"io"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/mbriggs/grail/migrate"
)

func checkShopBoot(t *testing.T, backend, app, dir string, env []string) {
	t.Helper()
	ctx, cancel := context.WithTimeout(t.Context(), 45*time.Second)
	defer cancel()
	env = append(env,
		"RESET_KEY="+strings.Repeat("ab", 32), "RESET_OUTBOX="+t.TempDir(),
		"RESET_ORIGIN=https://shop.example", "RESET_FROM=reset@shop.example",
		"GRAIL_ADDR=127.0.0.1:0", "GRAIL_TRUSTED_PROXIES=")
	command := func(name string, override ...string) *exec.Cmd {
		cmd := exec.CommandContext(ctx, filepath.Join(dir, name))
		cmd.Dir = app
		cmd.Env = append(env, override...)
		return cmd
	}
	for _, name := range []string{"shop", "passwords"} {
		if backend == "sqlite" {
			path := filepath.Join(dir, name+".sqlite3")
			bootFailure(t, command(name, "GRAIL_SQLITE_PATH="+path), "db:prepare")
			if _, err := os.Stat(path); !os.IsNotExist(err) {
				t.Errorf("%s created a database during startup", name)
			}
		} else {
			bootFailure(t, command(name, "DATABASE_URL=postgres://localhost:bad/shop?password=private-credential"), "DATABASE_URL")
		}
	}
	bootFailure(t, command("passwords", "RESET_KEY=private-credential"), "RESET_KEY")
	runShopProcess(t, command("shop"), "listening addr=", func(log string) {
		_, address, _ := strings.Cut(log, "listening addr=")
		req, err := http.NewRequestWithContext(ctx, "GET", "http://"+strings.TrimSpace(address)+"/up.json", nil)
		if err != nil {
			t.Fatal(err)
		}
		resp, err := http.DefaultClient.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		defer resp.Body.Close()
		data, err := io.ReadAll(resp.Body)
		if err != nil || resp.StatusCode != 200 || !bytes.Contains(data, []byte(`"status":"up"`)) {
			t.Fatal("health check failed", resp.StatusCode, err)
		}
	})
	out := runShopProcess(t, command("passwords"), "source=application.active_job", nil)
	if strings.Contains(out, "private-job-secret") {
		t.Fatal("logged job contents")
	}
	for _, field := range []string{"queue=passwords.reset", "attempt=1", "job_id="} {
		if !strings.Contains(out, field) {
			t.Errorf("missing %s in worker report", field)
		}
	}
	if _, err := migrate.Create(filepath.Join(app, "db/migrate"), "pending_at_boot", "SELECT 1;", "SELECT 1;"); err != nil {
		t.Fatal(err)
	}
	for _, name := range []string{"shop", "passwords"} {
		bootFailure(t, command(name), "pending_at_boot.sql")
	}
}

func bootFailure(t *testing.T, cmd *exec.Cmd, want string) {
	t.Helper()
	out, err := cmd.CombinedOutput()
	if strings.Contains(string(out), "private-credential") {
		t.Errorf("%s leaked a credential", filepath.Base(cmd.Path))
		return
	}
	if _, ok := errors.AsType[*exec.ExitError](err); !ok || !strings.Contains(string(out), want) {
		t.Errorf("%s expected startup failure mentioning %q, got %v: %s", filepath.Base(cmd.Path), want, err, out)
	}
}

type bootLog struct {
	data  bytes.Buffer
	match string
	ready chan string
}

func (l *bootLog) Write(p []byte) (int, error) {
	n, err := l.data.Write(p)
	if l.ready != nil && bytes.Contains(l.data.Bytes(), []byte(l.match)) && bytes.HasSuffix(l.data.Bytes(), []byte("\n")) {
		l.ready <- l.data.String()
		l.ready = nil
	}
	return n, err
}

// Observe readiness from the child itself. Never reserve a port or guess
// how long it takes a worker to reach its first job.
func runShopProcess(t *testing.T, cmd *exec.Cmd, match string, check func(string)) string {
	t.Helper()
	ready := make(chan string, 1)
	log := &bootLog{match: match, ready: ready}
	cmd.Stderr = log
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	done := make(chan error, 1)
	go func() {
		done <- cmd.Wait()
		close(done)
	}()
	select {
	case err := <-done:
		t.Fatalf("%s exited before %q: %v %s", cmd.Path, match, err, log.data.String())
	case line := <-ready:
		defer func() {
			cmd.Process.Kill()
			<-done
		}()
		if check != nil {
			check(line)
		}
		if err := cmd.Process.Signal(os.Interrupt); err != nil {
			t.Fatal(err)
		}
		if err := <-done; err != nil {
			t.Fatalf("%s shutdown: %v %s", cmd.Path, err, log.data.String())
		}
	}
	return log.data.String()
}
