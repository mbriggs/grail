package main

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"grail/internal/testdb"
)

func TestNewApp(t *testing.T) {
	t.Parallel()
	root, err := filepath.Abs("../..")
	if err != nil {
		t.Fatal(err)
	}
	for _, backend := range []string{"sqlite", "postgres"} {
		t.Run(backend, func(t *testing.T) {
			t.Parallel()
			app := filepath.Join(t.TempDir(), "my shop")
			args := []string{"new", "--source", root, "--module", "example.com/shop"}
			env := append(os.Environ(), "GRAIL_ROOT="+root, "GOWORK=off", "GRAIL_ENV=development")
			if backend == "sqlite" {
				args = append(args, "--sqlite")
				env = append(env, "GRAIL_SQLITE_PATH=", "DATABASE_URL=invalid")
			} else {
				db := testdb.Postgres(t)
				conn := db.Config().ConnString()
				env = append(env, "DATABASE_URL="+conn, "GRAIL_APP_TEST_URL="+conn, "GRAIL_SQLITE_PATH=unrelated.sqlite3")
			}
			if err := run(t.Context(), append(args, app)); err != nil {
				t.Fatal(err)
			}
			command := func(name string, args ...string) {
				t.Helper()
				cmd := exec.CommandContext(t.Context(), name, args...)
				cmd.Dir = app
				cmd.Env = env
				if out, err := cmd.CombinedOutput(); err != nil {
					t.Fatalf("%s %v: %v\n%s", name, args, err, out)
				}
			}
			bin := filepath.Join(app, "bin/grail")
			appEnv := map[string]string{
				"GRAIL_ROOT": root,
				"GOWORK":     "off",
				"GRAIL_ENV":  "development",
			}
			if backend == "sqlite" {
				appEnv["GRAIL_SQLITE_PATH"] = "db/development.sqlite3"
				appEnv["DATABASE_URL"] = "invalid"
			} else {
				appEnv["GRAIL_SQLITE_PATH"] = ""
				for _, kv := range env {
					if v, ok := strings.CutPrefix(kv, "DATABASE_URL="); ok {
						appEnv["DATABASE_URL"] = v
					}
				}
			}
			appCLI := cli{dir: app, env: appEnv}
			inApp := func(args ...string) {
				t.Helper()
				if err := appCLI.run(t.Context(), args); err != nil {
					t.Fatalf("grail %v: %v", args, err)
				}
			}
			subTest := []string{"test", "-trimpath", "-count=1", "-shuffle=on"}
			if raceEnabled {
				subTest = append(subTest, "-race")
			}
			subTest = append(subTest, "-gcflags=-N -l -dwarf=false", "-ldflags=-s -w", "./...")
			command("go", subTest...)
			inApp("g", "scaffold", "Product", "name:string", "inventory_count:integer")
			command(bin, "db:prepare")
			edit := func(file, from, to string) {
				t.Helper()
				path := filepath.Join(app, file)
				data, err := os.ReadFile(path)
				if err != nil {
					t.Fatal(err)
				}
				if !strings.Contains(string(data), from) {
					t.Fatalf("missing %q in %s", from, file)
				}
				if err := os.WriteFile(path, []byte(strings.Replace(string(data), from, to, 1)), 0644); err != nil {
					t.Fatal(err)
				}
			}
			edit("domain/product.go", "return errs", `if in.InventoryCount < 0 { errs.Add(Products.InventoryCount, "Cannot have negative stock.") }
 return errs`)
			edit("web/products_test.go", `path := request(base, values, 303)`, `if !strings.Contains(request(base,url.Values{"product[name]":{"Cup"},"product[inventory_count]":{"-1"}},422).Body.String(),"Cannot have negative stock.") { t.Fatal("custom validation missing") }
 path := request(base, values, 303)`)
			inApp("generate", "scaffold", "Person", "email:string")
			inApp("db:migrate")
			inApp("db:generate", "--check")
			command("go", subTest...)
		})
	}
}

func TestNewAppRejectsInvalidTargets(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	for _, args := range [][]string{{dir}, {"--module", "grail", filepath.Join(dir, "shop")}, {"--module", "bad module", filepath.Join(dir, "bad")}} {
		if err := newApp(t.Context(), args); err == nil {
			t.Fatalf("accepted %v", args)
		}
	}
	if files, err := os.ReadDir(dir); err != nil || len(files) != 0 {
		t.Fatal(files, err)
	}
}
