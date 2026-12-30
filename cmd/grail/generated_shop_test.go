package main

import (
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// shopFlags are the GOFLAGS for a generated application. Compiling its many small packages
// without optimization is much faster. All commands need the same flags to reuse each other's
// packages. Without a pattern, -gcflags covers only the packages a command names.
func shopFlags(module string) string {
	return strings.TrimSpace(os.Getenv("GOFLAGS") + " -trimpath '-gcflags=" + module + "/...=-N -l -dwarf=false' '-ldflags=-s -w'")
}

// generatedShop is a generated SQLite application that a test can change and run.
type generatedShop struct {
	*testing.T
	app cli
}

func newGeneratedShop(t *testing.T) generatedShop {
	t.Helper()
	source, err := filepath.Abs("../..")
	if err != nil {
		t.Fatal(err)
	}
	app := cli{dir: filepath.Join(t.TempDir(), "shop"), env: map[string]string{"GOFLAGS": shopFlags("example.org/shop"), "GOWORK": "off", "GRAIL_ROOT": source, "GRAIL_ENV": "development", "DATABASE_URL": "", "GRAIL_SQLITE_PATH": "db/development.sqlite3"}}
	if err := run(t.Context(), []string{"new", "--source", source, "--module", "example.org/shop", "--sqlite", app.dir}); err != nil {
		t.Fatal(err)
	}
	return generatedShop{t, app}
}

func (s generatedShop) command(name string, args ...string) (string, error) {
	ctx, cancel := context.WithTimeout(s.Context(), 5*time.Minute)
	defer cancel()
	cmd := exec.CommandContext(ctx, name, args...) //nolint:gosec // All commands are literal test cases.
	cmd.Dir, cmd.Env = s.app.dir, s.app.environ()
	out, err := cmd.CombinedOutput()
	return string(out), err
}

// grail runs a command in this process, so that its code counts as covered.
func (s generatedShop) grail(args ...string) (string, error) {
	var out strings.Builder
	app := s.app
	app.out = &out
	err := app.run(s.Context(), args)
	return out.String(), err
}

func (s generatedShop) generate(args ...string) string {
	s.Helper()
	out, err := s.grail(args...)
	if err != nil {
		s.Fatal(args, err)
	}
	return out
}

func (s generatedShop) run(name string, args ...string) string {
	s.Helper()
	out, err := s.command(name, args...)
	if err != nil {
		s.Fatalf("%v: %v\n%s", args, err, out)
	}
	return out
}

func (s generatedShop) read(path string) string {
	s.Helper()
	src, err := sourceRoot(s.T, s.app.dir).ReadFile(path)
	if err != nil {
		s.Fatal(err)
	}
	return string(src)
}

func (s generatedShop) write(path, src string) {
	s.Helper()
	root := sourceRoot(s.T, s.app.dir)
	if err := root.MkdirAll(filepath.Dir(path), 0750); err != nil {
		s.Fatal(err)
	}
	if err := root.WriteFile(path, []byte(src), 0600); err != nil {
		s.Fatal(err)
	}
}
