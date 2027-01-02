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

// An installed grail runs the bin/grail of the application around it, from any directory.
// The stand-in for go tool grail is the same program, as in a real application.
func TestHandOver(t *testing.T) {
	t.Parallel()
	bin := filepath.Join(t.TempDir(), "grail")
	if out, err := exec.CommandContext(t.Context(), "go", "build", "-o", bin, ".").CombinedOutput(); err != nil { //nolint:gosec // A path in the test's own directory.
		t.Fatalf("%v\n%s", err, out)
	}
	// macOS examines a new program before its first run, which takes long on a busy machine.
	// That must not count as a command that never ends.
	if out, err := exec.CommandContext(t.Context(), bin, "help").CombinedOutput(); err != nil { //nolint:gosec // Built above.
		t.Fatalf("%v\n%s", err, out)
	}
	app := t.TempDir()
	write := func(name, body string, mode os.FileMode) {
		t.Helper()
		path := filepath.Join(app, name)
		if err := os.MkdirAll(filepath.Dir(path), 0o750); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, []byte(body), mode); err != nil {
			t.Fatal(err)
		}
	}
	const older = "#!/bin/sh\nset -eu\ncd \"$(dirname \"$0\")/..\"\n"
	const script = "#!/bin/sh\nset -eu\nexport GRAIL_CALLED_FROM=\"${GRAIL_CALLED_FROM:-$PWD}\"\ncd \"$(dirname \"$0\")/..\"\n"
	run := "echo \"in $(basename \"$PWD\")\"\nexec '" + bin + "' --sqlite \"$@\"\n"
	write("shop/go.mod", "module example.com/shop\n", 0o600)
	write("shop/grail.json", "{}", 0o600)
	write("shop/bin/grail", script+run, 0o700)
	write("shop/web/bad.html.grail", "{{ data.Name", 0o600)
	write("shop/web/views/-x.html.grail", "{{data.Name}}\n", 0o600)
	// Applications in the same module, a repository without one, and a directory in the way.
	write("shop/apps/blog/grail.json", "{}", 0o600)
	write("shop/apps/blog/bin/grail", older+run, 0o700)
	write("shop/other/.git/HEAD", "", 0o600)
	write("shop/apps/blog/other/db", "", 0o600)
	write("shop/apps/plain/grail.json", "{}", 0o600)
	write("shop/apps/plain/bin/grail/keep", "", 0o600)

	const noDatabase = "DATABASE_URL or PGDATABASE is required"
	const missing = "unable to open database file" // So it runs with --sqlite.
	for _, c := range []struct {
		name, dir, program, args, want string
	}{
		{"root", "shop", bin, "db:version", "in shop\n|" + missing},
		{"subdirectory", "shop/web/views", bin, "db:version", "in shop\n|" + missing},
		{"flag given twice", "shop", bin, "--sqlite db:version", "in shop\n|" + missing},
		{"flag given twice to lint", "shop/web", bin, "--sqlite lint", "in shop\nbad.html.grail|"},
		{"flag given twice to an older script", "shop/apps/blog", "bin/grail", "--sqlite db:version", "in blog\nin blog\n|" + missing},
		{"file named db", "shop/apps/blog/other", bin, "db:version", "in blog\n|" + missing},
		{"script itself", "shop/web", "../bin/grail", "db:version", "in shop\n|" + missing},
		{"older inner application", "shop/apps/blog/bin", bin, "db:version", "in blog\n|" + missing},
		{"older script itself", "shop/apps/blog", "bin/grail", "db:version", "in blog\nin blog\n|" + missing},
		{"lint here", "shop/web", bin, "lint", "in shop\nbad.html.grail|"},
		{"lint a clean directory", "shop/web", bin, "lint views", "in shop\n|"},
		{"format a file here", "shop/web/views", bin, "fmt -- -x.html.grail", "in shop\n{{ data.Name }}\n|"},
		{"check here", "shop/web/views", bin, "fmt --check=true", "in shop\n|-x.html.grail: needs formatting"},
		{"another repository", "shop/other", bin, "db:version", noDatabase},
		{"no script", "shop/apps/plain", bin, "db:version", noDatabase},
		{"help", "shop", bin, "help", "grail new"},
		{"new", "shop", bin, "new", "usage: grail new"},
	} {
		t.Run(c.name, func(t *testing.T) {
			t.Parallel()
			ctx, cancel := context.WithTimeout(t.Context(), 30*time.Second)
			defer cancel()
			cmd := exec.CommandContext(ctx, c.program, strings.Fields(c.args)...) //nolint:gosec // Built above.
			cmd.Dir = filepath.Join(app, c.dir)
			if c.program != bin {
				cmd.Path = filepath.Join(cmd.Dir, c.program)
			}
			cmd.Env = append(os.Environ(), "DATABASE_URL=", "PGDATABASE=", "GRAIL_SQLITE_PATH=", "GRAIL_ENV=", calledFrom+"=")
			out, _ := cmd.CombinedOutput()
			if ctx.Err() != nil {
				t.Fatalf("it never ended: %.200s", out)
			}
			// The scripts say where they run, before the bar. Nothing may start after them.
			scripts, want, found := strings.Cut(c.want, "|")
			if !found {
				scripts, want = "", c.want
			}
			got, ok := strings.CutPrefix(string(out), scripts)
			if !ok || strings.HasPrefix(got, "in ") || !strings.Contains(got, want) {
				t.Errorf("got %q, want %q", out, c.want)
			}
		})
	}
}

// The server's children must not take themselves for the application's own grail.
func TestHandOverMark(t *testing.T) {
	t.Setenv(calledFrom, t.TempDir())
	if err := handOver([]string{"server"}); err != nil {
		t.Fatal(err)
	}
	if from, ok := os.LookupEnv(calledFrom); ok {
		t.Fatalf("a child would still see %q", from)
	}
}
