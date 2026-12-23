package main

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/mbriggs/grail/recordgen"
	"github.com/mbriggs/grail/schema"
)

func TestInvalidOwnership(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	app := cli{dir: dir}
	for _, targets := range []string{
		`{"package":"other","package":"shop","output":"shop/records.gen.go"}`,
		`{"package":"shop","output":"../shop/records.gen.go"}`,
		`{"package":"shop","output":"shop/records.gen.go","table":["products"]}`,
		`{"package":"shop","output":"shop/records.gen.go"},{"package":"people","output":"people/records.gen.go"}`,
		`{"package":"shop","output":"shop/records.gen.go","tables":["products"]},{"package":"people","output":"people/records.gen.go","tables":["products"]}`,
		`{"package":"shop","output":"shop/records.gen.go","tables":["products"]},{"package":"people","output":"shop/other.gen.go"}`,
	} {
		if err := os.WriteFile(filepath.Join(dir, "grail.json"), []byte(`{"records":[`+targets+`]}`), 0600); err != nil {
			t.Fatal(err)
		}
		if _, err := app.readPackages(); err == nil {
			t.Errorf("accepted conflicting configuration %s", targets)
		}
	}
}

func TestSQLOnlyTables(t *testing.T) {
	t.Parallel()
	app := cli{dir: t.TempDir()}
	read := func(config string) (packages, error) {
		t.Helper()
		if err := os.WriteFile(app.path("grail.json"), []byte(config), 0600); err != nil {
			t.Fatal(err)
		}
		return app.readPackages()
	}
	cfg, err := read(`{"sql_only":["events"],"records":[{"package":"shop","output":"shop/records.gen.go"}]}`)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := cfg.owner("events"); err == nil {
		t.Fatal("scaffold would reference a missing record")
	}
	for _, engine := range []recordgen.Target{recordgen.SQLite, recordgen.PostgreSQL} {
		groups, err := cfg.groupTables(engine, []schema.Table{{Name: "events"}, {Name: "products"}})
		if err != nil || len(groups) != 1 || len(groups[0]) != 1 || groups[0][0].Name != "products" {
			t.Fatal(groups, err)
		}
	}
	for _, config := range []string{
		`{"sql_only":["events","events"],"records":[{"package":"shop","output":"shop/records.gen.go"}]}`,
		`{"sql_only":["events"],"records":[{"package":"shop","output":"shop/records.gen.go","tables":["events"]}]}`,
	} {
		if _, err := read(config); err == nil {
			t.Fatal(config)
		}
	}
}
