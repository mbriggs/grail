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
	"runtime/debug"
	"slices"
	"strings"
)

const frameworkModule = "github.com/mbriggs/grail"

// A checkout build can carry a VCS-derived pseudo-version even when it
// has never been published. Only pin the version of a module installation.
func installedVersion(info *debug.BuildInfo) string {
	if info == nil || info.Main.Path != frameworkModule || info.Main.Replace != nil || info.Main.Version == "(devel)" {
		return ""
	}
	for _, setting := range info.Settings {
		if setting.Key == "vcs" {
			return ""
		}
	}
	return info.Main.Version
}

func sourceDirectory(path string) (string, error) {
	if path == "" {
		_, file, _, ok := runtime.Caller(0)
		if ok && filepath.IsAbs(file) {
			path = filepath.Join(filepath.Dir(file), "../..")
		}
	}
	const missing = "can't tell where your Grail checkout is. Run go install -trimpath=false ./cmd/grail in it, or pass its path with --source or GRAIL_ROOT"
	if path == "" {
		return "", errors.New(missing)
	}
	root, err := filepath.Abs(path)
	if err != nil {
		return "", err
	}
	data, err := readSource(root, "go.mod")
	if err != nil || !strings.HasPrefix(string(data), "module "+frameworkModule+"\n") {
		return "", errors.New(missing)
	}
	return root, nil
}

func newApp(ctx context.Context, args []string) error {
	return (cli{}).newApp(ctx, args)
}

func (c cli) newApp(ctx context.Context, args []string) error {
	flags := flag.NewFlagSet("new", flag.ContinueOnError)
	source := flags.String("source", c.getenv("GRAIL_ROOT"), "Grail checkout")
	module := flags.String("module", "", "Go module path (defaults to the directory name)")
	sqlite := flags.Bool("sqlite", false, "use SQLite instead of PostgreSQL")
	if err := parseFlags(flags, args); err != nil {
		return err
	}
	if i := slices.IndexFunc(flags.Args(), func(arg string) bool { return strings.HasPrefix(arg, "-") }); i > 0 {
		return fmt.Errorf("put %s before the directory", flags.Arg(i))
	}
	if flags.NArg() != 1 || flags.Arg(0) == "" {
		return errors.New("usage: grail new [--sqlite] [--module PATH] [--source CHECKOUT] DIRECTORY")
	}
	target, err := filepath.Abs(c.path(flags.Arg(0)))
	if err != nil {
		return err
	}
	if _, err := os.Lstat(target); !os.IsNotExist(err) {
		return fmt.Errorf("expected a new application directory: %s", target)
	}
	if *module == "" {
		*module = filepath.Base(target)
	}
	if !validAppModule(*module) {
		return fmt.Errorf("invalid application module %q", *module)
	}

	return c.createApp(ctx, target, *source, resource{Module: *module, SQLite: *sqlite})
}

func (c cli) createApp(ctx context.Context, target, source string, app resource) (result error) {
	parent := filepath.Dir(target)
	if err := os.MkdirAll(parent, 0750); err != nil {
		return err
	}
	stage, err := os.MkdirTemp(parent, ".grail-new-")
	if err != nil {
		return err
	}
	defer func() {
		if result != nil {
			result = errors.Join(result, os.RemoveAll(stage))
		}
	}()
	if err := c.populateApp(ctx, stage, source, app); err != nil {
		return err
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	if err := os.Rename(stage, target); err != nil {
		return err
	}
	fmt.Printf("Created %s\n", target)
	if !app.SQLite {
		fmt.Println("Set DATABASE_URL to a dedicated PostgreSQL database.")
	}
	fmt.Println("From the application directory run bin/grail db:prepare and bin/grail server.")
	return nil
}

func (c cli) populateApp(ctx context.Context, stage, source string, app resource) (result error) {
	root, err := os.OpenRoot(stage)
	if err != nil {
		return err
	}
	defer closeResource(root, &result)
	if err := writeGoMod(root, app.Module, source); err != nil {
		return err
	}
	if err := writeSkeleton(root, app); err != nil {
		return err
	}
	if err := c.tidyModule(ctx, stage); err != nil {
		return err
	}
	// Publish the same source permissions as a checkout, only after tidy succeeds.
	return root.Chmod(".", 0755)
}

func validAppModule(module string) bool {
	return !strings.HasPrefix(module, "-") && module != frameworkModule && !strings.HasPrefix(module, frameworkModule+"/") && !strings.ContainsAny(module, " \t\r\n")
}

func (c cli) tidyModule(ctx context.Context, dir string) error {
	cmd := exec.CommandContext(ctx, "go", "mod", "tidy")
	cmd.Dir = dir
	cmd.Env = append(c.environ(), "GOWORK=off")
	if _, err := cmd.Output(); err != nil {
		if exit, ok := errors.AsType[*exec.ExitError](err); ok {
			module, _ := c.applicationModule()
			return fmt.Errorf("%sgo mod tidy: %w\n%s", c.ungenerated(module, string(exit.Stderr)), err, exit.Stderr)
		}
		return fmt.Errorf("go mod tidy: %w", err)
	}
	return nil
}

func writeGoMod(stage *os.Root, module, source string) error {
	info, _ := debug.ReadBuildInfo()
	version := installedVersion(info)
	var replace string
	if source != "" || version == "" {
		root, err := sourceDirectory(source)
		if err != nil {
			return err
		}
		version = "v0.0.0"
		replace = fmt.Sprintf("\nreplace %s => %q\n", frameworkModule, root)
	}
	body := fmt.Sprintf("module %s\n\ngo 1.27.5\n\nrequire %s %s\n%s\ntool %s/cmd/grail\n", module, frameworkModule, version, replace, frameworkModule)
	return stage.WriteFile("go.mod", []byte(body), 0644)
}

func writeSkeleton(stage *os.Root, r resource) error {

	const config = `{
  "records": [
    {"package": "domain", "output": "domain/records.gen.go", "associations": true}
  ]
}
`
	if err := stage.WriteFile("grail.json", []byte(config), 0644); err != nil {
		return err
	}
	for _, dir := range []string{"bin", "cmd/migrate", "db/migrate", "internal/boot", "internal/testapp", "web/controllers", "web/views/layouts", "web/assets"} {
		if err := stage.MkdirAll(dir, 0755); err != nil {
			return err
		}
	}
	files := map[string]string{
		"main.go":                                  "main",
		"db/migrations.go":                         "migrations",
		"cmd/migrate/main.go":                      "migrate",
		"internal/boot/database.go":                "database",
		"internal/testapp/database.go":             "test_database",
		"web/routes.go":                            "routes",
		"web/assets/app.css":                       "app.css",
		"web/views.go":                             "files",
		applicationController:                      "views",
		"web/views/layouts/application.html.grail": "layout.html",
		"web/resources.go":                         "resources",
		"web/routes_test.go":                       "routes_test",
		"AGENTS.md":                                "agents.md",
	}
	for file, name := range files {
		data, err := r.render(name)
		if err != nil {
			return fmt.Errorf("%s: %w", file, err)
		}
		if err := stage.WriteFile(file, data, 0644); err != nil {
			return err
		}
	}
	wrapper := "#!/bin/sh\nset -eu\nexport GOWORK=off GRAIL_CALLED_FROM=\"${GRAIL_CALLED_FROM:-$PWD}\"\ncd \"$(dirname \"$0\")/..\"\n"
	if r.SQLite {
		wrapper += "exec go tool grail --sqlite \"$@\"\n"
	} else {
		wrapper += "unset GRAIL_SQLITE_PATH\nexec go tool grail \"$@\"\n"
	}
	if err := stage.WriteFile("bin/grail", []byte(wrapper), 0755); err != nil {
		return err
	}
	if err := stage.WriteFile("db/migrate/.keep", nil, 0644); err != nil {
		return err
	}
	const lintConfig = `version: "2"
linters:
  enable:
    - bidichk
    - bodyclose
    - durationcheck
    - errorlint
    - makezero
    - nilerr
    - noctx
    - sqlclosecheck
    - rowserrcheck
    - gosec
    - forbidigo
  settings:
    forbidigo:
      analyze-types: true
      forbid:
        - pattern: '^http\.(Get|Post|DefaultClient)$'
          pkg: '^net/http$'
          msg: Use a configured client with a request context
        - pattern: '^pgx\.RowTo(AddrOf)?StructByPos$'
          pkg: '^github\.com/jackc/pgx/v5$'
          msg: Scan columns explicitly by name
  exclusions:
    rules:
      - linters: [forbidigo]
        path: '_test\.go$'
        text: 'configured client'
`
	if err := stage.WriteFile(".golangci.yml", []byte(lintConfig), 0644); err != nil {
		return err
	}
	if err := stage.WriteFile(".gitignore", []byte("/db/*.sqlite3*\n.env\n"), 0644); err != nil {
		return err
	}
	return nil
}
