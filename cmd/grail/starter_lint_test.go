//go:build starterlint

package main

import (
	"os"
	"os/exec"
	"path/filepath"
	"testing"

	"github.com/mbriggs/grail/internal/testdb"
)

// Run from the static slice, where golangci-lint is a required dependency.
func TestStarterLint(t *testing.T) {
	root, err := filepath.Abs("../..")
	if err != nil {
		t.Fatal(err)
	}
	for _, backend := range []string{"sqlite", "postgres"} {
		t.Run(backend, func(t *testing.T) {
			app := cli{dir: filepath.Join(t.TempDir(), "shop"), env: map[string]string{"GOWORK": "off", "GRAIL_SQLITE_PATH": "", "GRAIL_ENV": "development"}}
			lite := backend == "sqlite"
			if lite {
				app.env["GRAIL_SQLITE_PATH"] = "db/development.sqlite3"
			} else {
				app.env["DATABASE_URL"] = testdb.Postgres(t).Config().ConnString()
			}
			if err := app.createApp(t.Context(), app.dir, root, resource{Module: "example.org/shop", SQLite: lite}); err != nil {
				t.Fatal(err)
			}
			lintApp := func() {
				t.Helper()
				cmd := exec.CommandContext(t.Context(), "golangci-lint", "run", "--allow-serial-runners", "./...")
				cmd.Dir = app.dir
				cmd.Env = append(os.Environ(), "GOWORK=off")
				cmd.Stdout, cmd.Stderr = os.Stderr, os.Stderr
				if err := cmd.Run(); err != nil {
					t.Error(err)
				}
			}
			lintApp()
			for _, args := range [][]string{{"g", "scaffold", "Product", "name:string"}, {"g", "authentication"}, {"g", "accounts"}, {"g", "oauth"}, {"g", "mcp"}, {"db:prepare"}} {
				if err := app.run(t.Context(), args); err != nil {
					t.Fatal(err)
				}
			}
			lintApp()
		})
	}
}
