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
	for _, backend := range []string{"sqlite", "postgres"} {
		t.Run(backend, func(t *testing.T) {
			root, err := filepath.Abs("../..")
			if err != nil {
				t.Fatal(err)
			}
			t.Setenv("GRAIL_ROOT", root)
			t.Setenv("GOWORK", "off")
			t.Setenv("GRAIL_ENV", "development")
			app := filepath.Join(t.TempDir(), "my shop")
			args := []string{"new", "--module", "example.com/shop"}
			if backend == "sqlite" {
				args = append(args, "--sqlite")
				t.Setenv("GRAIL_SQLITE_PATH", "")
				t.Setenv("DATABASE_URL", "invalid")
			} else {
				db := testdb.Postgres(t)
				t.Setenv("DATABASE_URL", db.Config().ConnString())
				t.Setenv("GRAIL_APP_TEST_URL", db.Config().ConnString())
				t.Setenv("GRAIL_SQLITE_PATH", "unrelated.sqlite3")
			}
			if err := run(t.Context(), append(args, app)); err != nil {
				t.Fatal(err)
			}
			command := func(name string, args ...string) {
				t.Helper()
				cmd := exec.CommandContext(t.Context(), name, args...)
				cmd.Dir = app
				if out, err := cmd.CombinedOutput(); err != nil {
					t.Fatalf("%s %v: %v\n%s", name, args, err, out)
				}
			}
			bin := filepath.Join(app, "bin/grail")
			command("go", "test", "-count=1", "./...")
			command(bin, "g", "scaffold", "Product", "name:string", "inventory_count:integer")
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
			command(bin, "generate", "scaffold", "Person", "email:string")
			command(bin, "db:migrate")
			command(bin, "db:generate", "--check")
			command("go", "test", "-count=1", "./...")
		})
	}
}

func TestNewAppRejectsInvalidTargets(t *testing.T) {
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
