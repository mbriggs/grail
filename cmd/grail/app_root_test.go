package main

import (
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

func TestNestedApplicationCommands(t *testing.T) {
	t.Parallel()
	root := t.TempDir()
	dir := filepath.Join(root, "web", "controllers")
	migrations := filepath.Join(root, "db", "migrate")
	for _, path := range []string{dir, migrations} {
		if err := os.MkdirAll(path, 0700); err != nil {
			t.Fatal(err)
		}
	}
	app := cli{dir: dir, env: map[string]string{"GRAIL_SQLITE_PATH": "", "GRAIL_ENV": "test", "DATABASE_URL": ""}}
	if err := app.run(t.Context(), []string{"g", "model", "Item", "name:string", "--sqlite"}); err != nil {
		t.Fatal(err)
	}
	paths, err := filepath.Glob(filepath.Join(migrations, "*.sql"))
	if err != nil || len(paths) != 1 {
		t.Fatal(paths, err)
	}
	source, err := os.ReadFile(paths[0])
	if err != nil || !strings.Contains(strings.ToUpper(string(source)), "INTEGER PRIMARY KEY") {
		t.Fatal(string(source), err)
	}
	if err := app.run(t.Context(), []string{"db:migrate", "--sqlite", "shop.db", "--dump=false"}); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(filepath.Join(root, "shop.db")); err != nil {
		t.Fatal(err)
	}
	for _, cmd := range []string{"fmt", "lint", "new"} {
		if got, err := app.applicationRoot(cmd); err != nil || got != dir {
			t.Fatal(cmd, got, err)
		}
	}
	if err := os.WriteFile(filepath.Join(root, "web", "go.mod"), []byte("module nested"), 0600); err != nil {
		t.Fatal(err)
	}
	if got, err := app.applicationRoot("server"); err != nil || got != dir {
		t.Fatal(got, err)
	}
}

func TestSQLiteFlagPosition(t *testing.T) {
	t.Parallel()
	for _, args := range [][]string{
		{"g", "--sqlite", "scaffold", "Product", "name"},
		{"g", "scaffold", "Product", "--sqlite", "name"},
		{"g", "scaffold", "Product", "name", "--sqlite"},
	} {
		got, err := sqlitePosition(args)
		if err != nil || !slices.Equal(got, []string{"g", "scaffold", "--sqlite", "Product", "name"}) {
			t.Fatal(args, got, err)
		}
	}
	if got, err := sqlitePosition([]string{"new", "shop", "--sqlite"}); err != nil || !slices.Equal(got, []string{"new", "--sqlite", "shop"}) {
		t.Fatal(got, err)
	}
	if _, err := sqlitePosition([]string{"new", "--sqlite", "shop", "--sqlite"}); err == nil {
		t.Fatal("accepted duplicate driver selection")
	}
}
