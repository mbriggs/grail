package main

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/mbriggs/grail/internal/testcases"
)

// The parts' commands are this program under other names, so a test sees what they'd run.
func TestMain(m *testing.M) {
	if log := os.Getenv("VERIFY_COMMANDS"); log != "" {
		if err := pretend(log, filepath.Base(os.Args[0]), os.Args[1:]); err != nil {
			fmt.Fprintln(os.Stderr, err)
			os.Exit(1)
		}
		os.Exit(0)
	}
	os.Exit(testcases.Run(m, nil))
}

func pretend(log, name string, args []string) error {
	file, err := os.OpenFile(log, os.O_APPEND|os.O_WRONLY|os.O_CREATE, 0600) //nolint:gosec // The test's own file.
	if err != nil {
		return err
	}
	line := name + " " + strings.Join(args, " ")
	if _, err := fmt.Fprintln(file, line); err != nil {
		return err
	}
	if err := file.Close(); err != nil {
		return err
	}
	if fail := os.Getenv("VERIFY_FAIL"); fail != "" && strings.Contains(line, fail) {
		return errors.New("told to fail")
	}
	if os.Getenv("PHASE") == "old" {
		if err := errors.Join(os.WriteFile("PostgreSQL.ready", nil, 0600), os.WriteFile("SQLite.ready", nil, 0600)); err != nil {
			return err
		}
		time.Sleep(200 * time.Millisecond)
	}
	for _, arg := range args {
		if path, ok := strings.CutPrefix(arg, "-coverprofile="); ok {
			if err := os.WriteFile(path, []byte("mode: atomic\n"), 0600); err != nil { //nolint:gosec // The test's own file.
				return err
			}
		}
	}
	switch {
	case strings.Contains(line, "-fuzz=") && os.Getenv("VERIFY_IDLE") == "":
		fmt.Println("fuzz: elapsed: 3s, execs: 325017 (108336/sec), new interesting: 11 (total: 202)")
	case strings.Contains(line, "-overlay="):
		fmt.Println(`{"Action":"output","Package":"p","Test":"TestOne","Output":"caught\n"}`)
		if !strings.Contains(os.Getenv("VERIFY_COMMANDS"), "passes") {
			fmt.Println(`{"Action":"fail","Package":"p","Test":"TestOne"}`)
		}
		return errors.New("a mistake")
	case strings.Contains(line, "-json"), strings.Contains(line, "test2json"):
		fmt.Println(`{"Action":"pass","Package":"p","Test":"TestOne"}`)
	case strings.HasPrefix(line, "git grep") && slices.Contains(args, "before"):
		fmt.Print("before:job/a_test.go:func TestOld(t *testing.T) {\nbefore:job/a_test.go:func TestMoved(t *testing.T) {\nbefore:job/a_test.go:func TestOne(t *testing.T) {\n")
	case strings.HasPrefix(line, "git grep"):
		fmt.Print("job/a_test.go:func TestOne(t *testing.T) {\ncache/b_test.go:func TestMoved(t *testing.T) {\n")
	case line == "git diff HEAD":
		fmt.Print(os.Getenv("VERIFY_DIFF"))
	case strings.HasPrefix(line, "git rev-parse"):
		fmt.Println("0123456789")
	case strings.HasPrefix(line, "docker port"):
		fmt.Println("127.0.0.1:5432")
	case name == "psql":
		fmt.Println("18.0")
	}
	return nil
}

// commands puts pretend programs on PATH, and returns what ran so far.
func commands(t *testing.T) func() string {
	t.Helper()
	program, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	dir := t.TempDir()
	for _, name := range strings.Fields("go git golangci-lint govulncheck docker psql initdb pg_ctl ffmpeg ffprobe bundle node tar") {
		if err := os.Symlink(program, filepath.Join(dir, name)); err != nil {
			t.Fatal(err)
		}
	}
	log := filepath.Join(dir, "log")
	t.Setenv("PATH", dir)
	t.Setenv("VERIFY_COMMANDS", log)
	t.Setenv("GORACE", "atexit_sleep_ms=0")
	t.Setenv("XDG_STATE_HOME", t.TempDir())
	t.Setenv("TMPDIR", t.TempDir())
	t.Setenv("GRAIL_PLAYWRIGHT", dir)
	for name := range references() {
		t.Setenv(name, dir)
	}
	t.Chdir("../..")
	return func() string {
		data, err := os.ReadFile(log) //nolint:gosec // The test's own file.
		if err != nil {
			t.Fatal(err)
		}
		return string(data)
	}
}

func TestParts(t *testing.T) {
	ran := commands(t)
	for _, w := range slices.Concat(everyday, slow) {
		for _, p := range w.parts {
			if p.name == "mistakes" { // TestPlant
				continue
			}
			var out bytes.Buffer
			log, err := os.Create(filepath.Join(t.TempDir(), "log"))
			if err != nil {
				t.Fatal(err)
			}
			err = errors.Join(p.run(runner{ctx: t.Context(), out: &out, log: log, tmp: t.TempDir(), packages: map[string]int64{}, times: 2}), log.Close())
			if p.name == "tests" { // The pretend tests cover nothing.
				if err == nil || !strings.Contains(err.Error(), "profile is empty") {
					t.Error(err)
				}
			} else if err != nil {
				t.Errorf("%s: %v\n%s", p.name, err, &out)
			}
		}
	}
	got := ran()
	for _, want := range []string{
		"go test ./job -run=^$ -fuzz=^TestOne$ -fuzztime=2m0s",
		"-tags=soak -count=1 -timeout=45m0s",
		"bundle exec go test -json -race -shuffle=on -count=1 -p=1 -timeout=20m -run=^TestBrowsers -skip=^TestBrowserTutorial$ ./cache ./job",
		"docker rm -f -v grail-postgres-",
		"golangci-lint run",
		"go build github.com/mbriggs/grail/...",
	} {
		if !strings.Contains(got, want) {
			t.Errorf("nothing ran %q:\n%s", want, got)
		}
	}
}

func TestRuns(t *testing.T) {
	ran := commands(t)
	run := func(args ...string) (string, error) {
		t.Helper()
		var out bytes.Buffer
		err := verify(t.Context(), args, &out)
		return out.String(), err
	}
	if out, err := run("drivers", "vulnerabilities"); err != nil || !strings.Contains(out, "drivers vulnerabilities passed") {
		t.Fatal(out, err)
	}
	if out, err := run("./job"); err != nil || !strings.Contains(ran(), "pg_ctl -D") {
		t.Fatal(out, err)
	}
	for _, args := range [][]string{{"unknown"}, {"-times=0", "fuzz"}, {"-unknown"}} {
		if _, err := run(args...); err == nil {
			t.Errorf("accepted %q", args)
		}
	}
	t.Setenv("VERIFY_FAIL", "govulncheck")
	out, err := run("slow", "drivers", "vulnerabilities")
	if err == nil || !strings.Contains(out, "FAIL  vulnerabilities") || !strings.Contains(out, "told to fail") || !strings.Contains(out, "ok    drivers") {
		t.Fatal(out, err)
	}
	_, logs, _ := strings.Cut(err.Error(), "Logs are in ")
	if data, readErr := os.ReadFile(filepath.Join(strings.TrimSpace(logs), "vulnerabilities.log")); readErr != nil || !strings.Contains(string(data), "told to fail") {
		t.Fatal(string(data), readErr)
	}
	if err := os.RemoveAll(strings.TrimSpace(logs)); err != nil {
		t.Fatal(err)
	}
	t.Setenv("GRAIL_AXE", "/missing")
	if _, err := run("guides"); err == nil || !strings.Contains(err.Error(), "$GRAIL_AXE") {
		t.Fatal(err)
	}
}

func TestRemoved(t *testing.T) {
	commands(t)
	show := func() string {
		t.Helper()
		var out bytes.Buffer
		if err := removed(runner{ctx: t.Context(), out: &out, log: io.Discard}); err != nil {
			t.Fatal(err)
		}
		return out.String()
	}
	if got := show(); !strings.Contains(got, "GRAIL_SINCE") {
		t.Fatal(got)
	}
	// Only a whole slow run that passed counts.
	for _, entry := range []record{{Run: "slow", Revision: "before"}, {Run: "slow", Revision: "failed", Failed: []string{"fuzz"}}, {Run: "fuzz", Revision: "part"}} {
		if err := entry.save(); err != nil {
			t.Fatal(err)
		}
	}
	if got, want := show(), "gone since before: ./job TestOld\ngone since before: ./job TestMoved, now in ./cache\n"; got != want {
		t.Fatalf("got %q", got)
	}
}

func TestPlant(t *testing.T) {
	commands(t)
	r := runner{ctx: t.Context(), log: io.Discard}
	m := mistake{file: "tools/verify/upgrade.go", test: "tools/verify.TestOne", before: "func upgrade(", after: "func broken(", message: "caught"}
	if err := r.plant(m, t.TempDir()); err != nil {
		t.Fatal(err)
	}
	m.message = "something else"
	if err := r.plant(m, t.TempDir()); err == nil {
		t.Error("accepted another failure")
	}
	m.message = "caught"
	t.Setenv("VERIFY_COMMANDS", filepath.Join(t.TempDir(), "passes"))
	if err := r.plant(m, t.TempDir()); err == nil {
		t.Error("accepted a mistake that failed something else")
	}
	m.before = "not in the file"
	if err := r.plant(m, t.TempDir()); err == nil {
		t.Error("accepted a mistake that can't be planted")
	}
}

func TestFuzzWithoutNewInputs(t *testing.T) {
	commands(t)
	t.Setenv("VERIFY_IDLE", "1")
	if err := fuzz(runner{ctx: t.Context(), log: io.Discard, times: 1}); err == nil || !strings.Contains(err.Error(), "no new inputs") {
		t.Fatal(err)
	}
}

func TestSourceChange(t *testing.T) {
	commands(t)
	edit := part{name: "edit", run: func(runner) error { return os.Setenv("VERIFY_DIFF", "an edit") }}
	r := runner{ctx: t.Context(), out: io.Discard, log: io.Discard, times: 1}
	t.Setenv("VERIFY_DIFF", "")
	if err := perform(r, "slow", []wave{{limit: 1, parts: []part{edit}}}); err == nil || !strings.Contains(err.Error(), "changed during the run") {
		t.Fatal(err)
	}
	if err := perform(r, "slow", nil); err == nil || !strings.Contains(err.Error(), "committed code") {
		t.Fatal(err)
	}
	if last, err := lastPassed(); last != "" || err != nil {
		t.Fatal(last, err)
	}
}

func TestLock(t *testing.T) {
	t.Setenv("XDG_STATE_HOME", t.TempDir())
	release, err := lock(t.Context(), io.Discard)
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(t.Context(), 100*time.Millisecond)
	defer cancel()
	var out bytes.Buffer
	if _, waitErr := lock(ctx, &out); !errors.Is(waitErr, context.DeadlineExceeded) || !strings.Contains(out.String(), "waiting") {
		t.Fatal(waitErr, out.String())
	}
	release()
	release, err = lock(t.Context(), io.Discard)
	if err != nil {
		t.Fatal(err)
	}
	release()
}
