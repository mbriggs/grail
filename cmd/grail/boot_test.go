package main

import (
	"bytes"
	"context"
	"errors"
	"io"
	"net"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/mbriggs/grail/internal/testcases"
	"github.com/mbriggs/grail/migrate"
)

// stopWhileStarting asks a program to stop while it waits for a database that never answers.
func stopWhileStarting(t *testing.T, cmd *exec.Cmd) (string, error) {
	t.Helper()
	silent, err := new(net.ListenConfig).Listen(t.Context(), "tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer func() {
		if closeErr := silent.Close(); closeErr != nil {
			t.Error(closeErr)
		}
	}()
	var out bytes.Buffer
	cmd.Stdout, cmd.Stderr = &out, &out
	cmd.Env = append(cmd.Env, "DATABASE_URL=postgres://shop@"+silent.Addr().String()+"/shop?sslmode=disable")
	if err = cmd.Start(); err != nil {
		t.Fatal(err)
	}
	conn, err := silent.Accept() // The program is starting now.
	if err != nil {
		t.Fatal(err)
	}
	if err = cmd.Process.Signal(os.Interrupt); err != nil {
		t.Error(err)
	}
	stopped := cmd.Wait()
	if err = conn.Close(); err != nil {
		t.Error(err)
	}
	return out.String(), stopped
}

func checkShopBoot(t *testing.T, backend, app, dir string, env []string) {
	t.Helper()
	// Each launch may need a fresh build. Time spent on an earlier check
	// must not consume the next process's startup deadline.
	launchContext := func() context.Context {
		ctx, cancel := context.WithTimeout(t.Context(), 90*time.Second)
		t.Cleanup(cancel)
		return ctx
	}
	env = append(env,
		"SMTP_ADDRESS=", "RESET_KEY="+strings.Repeat("ab", 32), "MAIL_OUTBOX="+t.TempDir(),
		"RESET_ORIGIN=https://shop.example", "RESET_FROM=reset@shop.example",
		"GRAIL_ADDR=127.0.0.1:0", "GRAIL_TRUSTED_PROXIES=", "SECRET_KEY_BASE="+strings.Repeat("cd", 32))
	command := func(name string, override ...string) *exec.Cmd {
		switch name {
		case "shop", "worker", "grail":
		default:
			t.Fatalf("unknown shop binary %q", name)
		}
		// #nosec G204 -- Only the three binaries built into the private test directory above.
		cmd := exec.CommandContext(launchContext(), filepath.Join(dir, name))
		cmd.WaitDelay = 10 * time.Second
		cmd.Dir = app
		cmd.Env = append(env, override...) //nolint:gocritic // The test builds a separate variant of the input.
		return cmd
	}
	for _, name := range []string{"shop", "worker"} {
		if backend == "sqlite" {
			path := filepath.Join(dir, name+".sqlite3")
			bootFailure(t, command(name, "GRAIL_SQLITE_PATH="+path), "db:prepare")
			if _, err := os.Stat(path); !os.IsNotExist(err) {
				t.Errorf("%s created a database during startup", name)
			}
		} else {
			bootFailure(t, command(name, "DATABASE_URL=postgres://localhost:bad/shop?password=private-credential"), "DATABASE_URL")
		}
		for _, key := range []string{"private-credential", strings.Repeat("ab", 31)} {
			bootFailure(t, command(name, "RESET_KEY="+key, "GRAIL_ADDR=bad"), "RESET_KEY")
		}
	}
	if backend == "postgres" {
		for _, name := range []string{"shop", "worker"} {
			if out, err := stopWhileStarting(t, command(name)); err != nil {
				t.Errorf("%s stopped while starting: %v\n%s", name, err, out)
			}
		}
		// A deploy goes ahead when the check exits without an error.
		check := command("worker")
		check.Args = append(check.Args, "check")
		if out, err := stopWhileStarting(t, check); err == nil {
			t.Errorf("a check that never finished passed\n%s", out)
		}
	}
	// Neither may guess where it runs, or serve another environment's database.
	bootFailure(t, command("shop", "GRAIL_ENV="), "set GRAIL_ENV")
	for _, name := range []string{"shop", "worker"} {
		bootFailure(t, command(name, "GRAIL_ENV=prod", "DATABASE_URL=postgres://localhost:bad/shop"), "unknown GRAIL_ENV")
		bootFailure(t, command(name, "GRAIL_ENV=test", "GRAIL_SQLITE_PATH="+filepath.Join(app, "db/development.sqlite3")), "belongs to environment")
	}
	standalone := command("worker")
	if backend == "sqlite" {
		standalone.Env = append(standalone.Env, "GRAIL_SQLITE_PATH="+filepath.Join(app, "db/development.sqlite3"))
	}
	standalone.Dir = dir
	standalone.Args = append(standalone.Args, "check")
	if out, err := standalone.CombinedOutput(); err != nil {
		t.Fatal("standalone worker", err, string(out))
	}
	check := command("worker")
	check.Args = append(check.Args, "check")
	if out, err := check.CombinedOutput(); err != nil || strings.TrimSpace(string(out)) != "Worker configuration is valid." {
		t.Fatal(err, string(out))
	}
	relay := command("worker", "MAIL_ONLY_TO=@example.org", "MAIL_OUTBOX=", "SMTP_ADDRESS=smtp.example.org", "SMTP_PORT=2525", "SMTP_TLS=true", "SMTP_DOMAIN=", "SMTP_USERNAME=", "SMTP_PASSWORD=")
	relay.Args = append(relay.Args, "check")
	if out, err := relay.CombinedOutput(); err != nil {
		t.Fatal(err, string(out))
	}
	staging := command("worker", "MAIL_ONLY_TO=", "MAIL_OUTBOX=", "SMTP_ADDRESS=smtp.example.org")
	staging.Args = append(staging.Args, "check")
	bootFailure(t, staging, "set MAIL_ONLY_TO")
	// The rest of the queues must run in an app that never set up resets.
	off := command("worker", "MAIL_OUTBOX=", "RESET_KEY=", "RESET_ORIGIN=", "RESET_FROM=")
	off.Args = append(off.Args, "check")
	if out, err := off.CombinedOutput(); err != nil || !bytes.Contains(out, []byte("password resets are off")) || !bytes.Contains(out, []byte("Worker configuration is valid.")) {
		t.Fatal(err, string(out))
	}
	invalid := command("worker", "RESET_ORIGIN=http://private-credential")
	invalid.Args = append(invalid.Args, "check")
	bootFailure(t, invalid, "HTTPS origin")
	typo := command("worker")
	typo.Args = append(typo.Args, "chek")
	bootFailure(t, typo, "usage: worker")
	runShopProcess(t, command("shop"), "listening addr=", func(log string) {
		_, address, _ := strings.Cut(log, "listening addr=")
		req, err := http.NewRequestWithContext(launchContext(), "GET", "http://"+strings.TrimSpace(address)+"/up.json", nil)
		if err != nil {
			t.Fatal(err)
		}
		resp, err := http.DefaultClient.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		defer func() {
			if closeErr := resp.Body.Close(); closeErr != nil {
				t.Error(closeErr)
			}
		}()
		data, err := io.ReadAll(resp.Body)
		if err != nil || resp.StatusCode != 200 || !bytes.Contains(data, []byte(`"status":"up"`)) {
			t.Fatal("health check failed", resp.StatusCode, err)
		}
	})
	if backend == "sqlite" {
		// No explicit path. Neither binary may use the development file.
		const production = "GRAIL_ENV=production"
		bootFailure(t, command("shop", production, "GRAIL_ALLOWED_HOSTS="), "GRAIL_ALLOWED_HOSTS")
		bootFailure(t, command("shop", production, "GRAIL_ALLOWED_HOSTS=localhost", "GRAIL_TRUSTED_PROXIES=127.0.0.1/32"), "production.sqlite3")
		missing := command("worker", production)
		missing.Args = append(missing.Args, "check")
		bootFailure(t, missing, "production.sqlite3")
		prepare := testcases.GrailCommand(launchContext(), "db:prepare")
		prepare.Dir = app
		prepare.Env = append(env, production) //nolint:gocritic // The test builds a separate variant of the input.
		if out, err := prepare.CombinedOutput(); err != nil {
			t.Fatal(err, string(out))
		}
		worker := command("worker", production)
		worker.Args = append(worker.Args, "check")
		if out, err := worker.CombinedOutput(); err != nil {
			t.Fatal(err, string(out))
		}
	}
	database := env
	for _, env := range []string{"production", "development"} {
		trusted := ""
		if env == "production" {
			trusted = "127.0.0.1/32"
		}
		if backend == "postgres" {
			relabel(t, database, env)
		}
		if env == "production" {
			// Two servers with keys of their own would each forget the other's visitors.
			bootFailure(t, command("shop", "GRAIL_ENV="+env, "GRAIL_ALLOWED_HOSTS=localhost", "GRAIL_TRUSTED_PROXIES="+trusted, "SECRET_KEY_BASE="), "SECRET_KEY_BASE")
		}
		server := command("grail", "GRAIL_ENV="+env, "GRAIL_RELOAD_VIEWS=1", "GRAIL_ALLOWED_HOSTS=127.0.0.1,localhost", "GRAIL_TRUSTED_PROXIES="+trusted)
		server.Args = append(server.Args, "server")
		checkServerEdits(t, launchContext(), server, app, env == "development")
	}
	out := runShopProcess(t, command("worker"), "source=application.active_job", nil)
	if strings.Contains(out, "private-job-secret") {
		t.Fatal("logged job contents")
	}
	var failure string
	for line := range strings.Lines(out) {
		if strings.Contains(line, "source=application.active_job") {
			failure = line
		}
	}
	for _, field := range []string{"queue=passwords.reset", "attempt=1", "job_id=", "request_id=boot-42"} {
		if !strings.Contains(failure, field) {
			t.Errorf("missing %s in worker report", field)
		}
	}
	// The web app can boot without an outbox. Only the generated worker
	// rejects this configuration, and its failure must stop the pair.
	pair := command("grail", "MAIL_OUTBOX=")
	pair.Args = append(pair.Args, "server", "--no-reload", "--worker", "./cmd/worker")
	bootFailure(t, pair, "set MAIL_OUTBOX")
	if _, err := migrate.Create(filepath.Join(app, "db/migrate"), "pending_at_boot", "SELECT 1;", "SELECT 1;"); err != nil {
		t.Fatal(err)
	}
	for _, name := range []string{"shop", "worker"} {
		packagePath := "."
		if name == "worker" {
			packagePath = "./cmd/worker"
		}
		build := testcases.GoCommand(launchContext(), "build", "-o", filepath.Join(dir, name), packagePath)
		build.Dir, build.Env = app, env
		if out, err := build.CombinedOutput(); err != nil {
			t.Fatal(err, string(out))
		}
		bootFailure(t, command(name), "pending_at_boot.sql")
	}
	checkMigrateCommand(t, launchContext(), backend, app, dir, env)
	worker := command("worker")
	worker.Args = append(worker.Args, "check")
	if out, err := worker.CombinedOutput(); err != nil {
		t.Fatal("after the migrate command", err, string(out))
	}
}

// An image has no Go or checkout, only the binary and PostgreSQL's own variables.
func checkMigrateCommand(t *testing.T, ctx context.Context, backend, app, dir string, env []string) {
	t.Helper()
	binary := filepath.Join(dir, "migrate")
	build := testcases.GoCommand(ctx, "build", "-o", binary, "./cmd/migrate")
	build.Dir, build.Env = app, env
	if out, err := build.CombinedOutput(); err != nil {
		t.Fatal(err, string(out))
	}
	command := func(override ...string) *exec.Cmd {
		cmd := exec.CommandContext(ctx, binary)                  // #nosec G204 -- Built above in the test's own directory.
		cmd.Dir, cmd.Env = t.TempDir(), append(env, override...) //nolint:gocritic // The test builds a separate variant of the input.
		return cmd
	}
	bootFailure(t, command("GRAIL_ENV=prod"), "unknown GRAIL_ENV")
	help := command()
	help.Args = append(help.Args, "--help")
	bootFailure(t, help, "usage: migrate")
	settings := []string{"GRAIL_SQLITE_PATH=" + filepath.Join(app, "db/development.sqlite3")}
	if backend == "sqlite" {
		bootFailure(t, command("GRAIL_SQLITE_PATH="), "GRAIL_SQLITE_PATH")
	} else {
		bootFailure(t, command("DATABASE_URL=postgres://localhost:bad/shop?password=private-credential"), "invalid database settings")
		bootFailure(t, command("DATABASE_URL=", "PGDATABASE=", "PGHOST=localhost"), "PGDATABASE")
		settings = databaseVariables(t, env)
	}
	for _, want := range []string{"pending_at_boot", "The database is up to date."} {
		out, err := command(settings...).CombinedOutput()
		if err != nil || !strings.Contains(string(out), want) {
			t.Fatalf("got %v, want %q: %s", err, want, out)
		}
	}
	if backend == "sqlite" {
		return
	}
	// The worker and the command line take the same variables, and so does pg_dump.
	for name, args := range map[string][]string{"worker": {"check"}, "grail": {"db:schema:dump", "--schema", filepath.Join(t.TempDir(), "schema.sql")}} {
		cmd := command(settings...)
		cmd.Path, cmd.Args, cmd.Dir = filepath.Join(dir, name), append([]string{name}, args...), app
		out, err := cmd.CombinedOutput()
		if err != nil || (name == "grail") != strings.Contains(string(out), "from PGDATABASE") {
			t.Errorf("%s with PostgreSQL's variables: %v, %s", name, err, out)
		}
	}
}

func databaseVariables(t *testing.T, env []string) []string {
	t.Helper()
	var url string
	for _, pair := range env {
		if value, ok := strings.CutPrefix(pair, "DATABASE_URL="); ok {
			url = value
		}
	}
	cfg, err := pgx.ParseConfig(url)
	if err != nil {
		t.Fatal(err)
	}
	return []string{"GRAIL_SQLITE_PATH=", "DATABASE_URL=", "PGDATABASE=" + cfg.Database, "PGHOST=" + cfg.Host, "PGPORT=" + strconv.Itoa(int(cfg.Port)),
		"PGUSER=" + cfg.User, "PGPASSWORD=" + cfg.Password, "PGSSLMODE=disable"}
}

func bootFailure(t *testing.T, cmd *exec.Cmd, want string) {
	t.Helper()
	out, err := cmd.CombinedOutput()
	if strings.Contains(string(out), "private-credential") || strings.Contains(string(out), strings.Repeat("ab", 31)) {
		t.Errorf("%s leaked a credential", filepath.Base(cmd.Path))
		return
	}
	if exit, ok := errors.AsType[*exec.ExitError](err); !ok || exit.ExitCode() != 1 || strings.Contains(string(out), "panic:") || !strings.Contains(string(out), want) {
		t.Errorf("%s expected startup failure mentioning %q, got %v: %s", filepath.Base(cmd.Path), want, err, out)
	}
}

type bootLog struct {
	ready chan string
	match string
	data  bytes.Buffer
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
		// A failed readiness check can stop the test before graceful shutdown.
		stopped := false
		defer func() {
			if stopped {
				return
			}
			if err := cmd.Process.Kill(); err != nil && !errors.Is(err, os.ErrProcessDone) {
				t.Error(err)
			}
			var exit *exec.ExitError
			if err := <-done; err != nil && !errors.As(err, &exit) {
				t.Error(err)
			}
		}()
		if check != nil {
			check(line)
		}
		if err := cmd.Process.Signal(os.Interrupt); err != nil {
			t.Fatal(err)
		}
		err := <-done
		stopped = true
		if err != nil {
			t.Fatalf("%s shutdown: %v %s", cmd.Path, err, log.data.String())
		}
	}
	return log.data.String()
}

func checkRejected(t *testing.T, ctx context.Context, target string) {
	t.Helper()
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, target, nil)
	if err != nil {
		t.Fatal(err)
	}
	req.Header.Set("Accept", "text/html")
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	data, err := io.ReadAll(resp.Body)
	if closeErr := resp.Body.Close(); closeErr != nil {
		t.Error(closeErr)
	}
	if err != nil || resp.StatusCode != http.StatusServiceUnavailable || !bytes.Contains(data, []byte("session/new.html.grail:2:")) {
		t.Fatalf("expected the template error, got %s %q, %v", resp.Status, data, err)
	}
}

// Use one listener across all edits. Check both the CLI environment
// and the generated application's template source selection.
func checkServerEdits(t *testing.T, ctx context.Context, server *exec.Cmd, app string, development bool) {
	t.Helper()
	root := sourceRoot(t, app)
	const file = "web/views/session/new.html.grail"
	original, err := root.ReadFile(file)
	if err != nil {
		t.Fatal(err)
	}
	write := func(data []byte) {
		t.Helper()
		if err := root.WriteFile(file, data, 0600); err != nil {
			t.Fatal(err)
		}
	}
	defer write(original)
	log := runShopProcess(t, server, "listening addr=", func(line string) {
		_, address, _ := strings.Cut(line, "listening addr=")
		base := "http://" + strings.TrimSpace(address)
		for _, path := range []string{"/up", "/up.json"} {
			req, requestErr := http.NewRequestWithContext(ctx, http.MethodGet, base+path, nil)
			if requestErr != nil {
				t.Fatal(requestErr)
			}
			// A direct probe bypasses the production proxy and host checks.
			req.Host = "probe.internal"
			response, probeErr := http.DefaultClient.Do(req)
			if probeErr != nil {
				t.Fatal(probeErr)
			}
			if closeErr := response.Body.Close(); closeErr != nil {
				t.Error(closeErr)
			}
			if response.StatusCode != http.StatusOK {
				t.Errorf("direct probe %s: %s", path, response.Status)
			}
		}
		target := base + "/session/new"
		check := func(version string) {
			t.Helper()
			req, err := http.NewRequestWithContext(ctx, "GET", target, nil)
			if err != nil {
				t.Fatal(err)
			}
			if !development {
				req.Header.Set("X-Forwarded-Proto", "https")
				req.Header.Set("X-Forwarded-For", "192.0.2.1")
			}
			resp, err := http.DefaultClient.Do(req)
			if err != nil {
				t.Fatal(err)
			}
			defer func() {
				if closeErr := resp.Body.Close(); closeErr != nil {
					t.Error(closeErr)
				}
			}()
			data, err := io.ReadAll(resp.Body)
			// The import map's hash is the only inline content the policy allows.
			policy := resp.Header.Get("Content-Security-Policy")
			if !strings.Contains(policy, "script-src "+resp.Request.URL.Host+"/assets/ 'sha256-") || strings.Contains(policy, "unsafe") || strings.Count(policy, "'sha256-") != 1 || !strings.Contains(policy, "'; worker-src 'none'") {
				t.Error("missing installed script policy")
			}
			if !development {
				if resp.Header.Get("Strict-Transport-Security") == "" {
					t.Error("missing production HTTPS policy")
				}
				version = ""
			}
			markers := bytes.Count(data, []byte("revision-"))
			valid := markers == 0 && version == "" || markers == 1 && version != "" && bytes.Contains(data, []byte(version))
			if err != nil || resp.StatusCode != 200 || !bytes.Contains(data, []byte("Sign in")) || bytes.Contains(data, []byte("view reload")) || !valid {
				t.Fatalf("expected form revision %q, status %d, read error %v", version, resp.StatusCode, err)
			}
		}
		check("")
		write(append([]byte("revision-a\n"), original...))
		check("revision-a")
		write([]byte("revision-x\n{{ data. }}"))
		// Development refuses a page that would hide the broken edit. The
		// second request finds the source unchanged since the failure.
		for range 2 {
			if development {
				checkRejected(t, ctx, target)
			} else {
				check("")
			}
		}
		write(append([]byte("revision-b\n"), original...))
		check("revision-b")
	})
	want := 0
	if development {
		want = 1
	}
	if strings.Count(log, "view reload:") != want || development && !strings.Contains(log, "session/new.html.grail:2:") {
		t.Fatalf("unexpected reload diagnostics: %s", log)
	}
}

// relabel changes a database's environment, as after copying it.
func relabel(t *testing.T, env []string, environment string) {
	t.Helper()
	var url string
	for _, pair := range env {
		if value, ok := strings.CutPrefix(pair, "DATABASE_URL="); ok {
			url = value
		}
	}
	conn, err := pgx.Connect(t.Context(), url)
	if err != nil {
		t.Fatal(err)
	}
	_, err = conn.Exec(t.Context(), "UPDATE grail_metadata SET value=$1 WHERE key='environment'", environment)
	if err = errors.Join(err, conn.Close(t.Context())); err != nil {
		t.Fatal(err)
	}
}
