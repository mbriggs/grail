package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
)

// This checkout's module path is grail. Resolve a local replacement until
// the framework has a published module path and version.
func sourceDirectory(path string) (string, error) {
	if path == "" {
		_, file, _, ok := runtime.Caller(0)
		if ok && filepath.IsAbs(file) {
			path = filepath.Join(filepath.Dir(file), "../..")
		}
	}
	root, err := filepath.Abs(path)
	if err != nil {
		return "", err
	}
	data, err := os.ReadFile(filepath.Join(root, "go.mod"))
	if err != nil || !strings.HasPrefix(string(data), "module grail\n") {
		return "", errors.New("set GRAIL_ROOT or pass --source pointing to a Grail checkout")
	}
	return root, nil
}

func newApp(ctx context.Context, args []string) error {
	flags := flag.NewFlagSet("new", flag.ContinueOnError)
	source := flags.String("source", os.Getenv("GRAIL_ROOT"), "Grail checkout")
	module := flags.String("module", "", "Go module path (defaults to the directory name)")
	sqlite := flags.Bool("sqlite", false, "use SQLite instead of PostgreSQL")
	if err := flags.Parse(args); err != nil {
		return err
	}
	if flags.NArg() != 1 || flags.Arg(0) == "" {
		return errors.New("usage: grail new [--sqlite] [--module PATH] [--source CHECKOUT] DIRECTORY")
	}
	target, err := filepath.Abs(flags.Arg(0))
	if err != nil {
		return err
	}
	if _, err := os.Lstat(target); !os.IsNotExist(err) {
		return fmt.Errorf("expected a new application directory: %s", target)
	}
	if *module == "" {
		*module = filepath.Base(target)
	}
	if strings.HasPrefix(*module, "-") || *module == "grail" || strings.HasPrefix(*module, "grail/") {
		return fmt.Errorf("invalid application module %q", *module)
	}
	root, err := sourceDirectory(*source)
	if err != nil {
		return err
	}
	parent := filepath.Dir(target)
	if err := os.MkdirAll(parent, 0755); err != nil {
		return err
	}
	stage, err := os.MkdirTemp(parent, ".grail-new-")
	if err != nil {
		return err
	}
	defer os.RemoveAll(stage)
	goCmd := func(args ...string) error {
		cmd := exec.CommandContext(ctx, "go", args...)
		cmd.Dir = stage
		cmd.Env = append(os.Environ(), "GOWORK=off")
		if output, err := cmd.CombinedOutput(); err != nil {
			return fmt.Errorf("go %s: %w\n%s", strings.Join(args, " "), err, output)
		}
		return nil
	}
	if err := goCmd("mod", "init", *module); err != nil {
		return err
	}
	if err := goCmd("mod", "edit", "-go=1.25.0", "-require=grail@v0.0.0", "-replace=grail="+root, "-tool=grail/cmd/grail"); err != nil {
		return err
	}
	if err := writeSkeleton(stage, resource{Module: *module, SQLite: *sqlite}); err != nil {
		return err
	}
	if err := goCmd("mod", "tidy"); err != nil {
		return err
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	if err := os.Chmod(stage, 0755); err != nil {
		return err
	}
	if err := os.Rename(stage, target); err != nil {
		return err
	}
	fmt.Printf("Created %s\n", target)
	if !*sqlite {
		fmt.Println("Set DATABASE_URL to a dedicated PostgreSQL database.")
	}
	fmt.Println("From the application directory run bin/grail db:prepare and bin/grail server.")
	return nil
}

func writeSkeleton(stage string, r resource) error {

	for _, dir := range []string{"bin", "db/migrate", "web"} {
		if err := os.MkdirAll(filepath.Join(stage, dir), 0755); err != nil {
			return err
		}
	}
	for file, name := range map[string]string{"main.go": "main", "web/routes.go": "routes", "web/routes_test.go": "routes_test"} {
		data, err := r.render(name)
		if err != nil {
			return fmt.Errorf("%s: %w", file, err)
		}
		if err := os.WriteFile(filepath.Join(stage, file), data, 0644); err != nil {
			return err
		}
	}
	wrapper := "#!/bin/sh\nset -eu\ncd \"$(dirname \"$0\")/..\"\nexport GOWORK=off\n"
	if r.SQLite {
		wrapper += "export GRAIL_SQLITE_PATH=\"${GRAIL_SQLITE_PATH:-db/development.sqlite3}\"\n"
	} else {
		wrapper += "unset GRAIL_SQLITE_PATH\n"
	}
	wrapper += "exec go tool grail \"$@\"\n"
	if err := os.WriteFile(filepath.Join(stage, "bin/grail"), []byte(wrapper), 0755); err != nil {
		return err
	}
	if err := os.WriteFile(filepath.Join(stage, "db/migrate/.keep"), nil, 0644); err != nil {
		return err
	}
	if err := os.WriteFile(filepath.Join(stage, ".gitignore"), []byte("/db/*.sqlite3*\n.env\n"), 0644); err != nil {
		return err
	}
	return nil
}
