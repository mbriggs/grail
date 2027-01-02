package main

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestUnlistedQueries(t *testing.T) {
	app := bareApp(t)
	write := func(name string, src ...string) {
		t.Helper()
		if err := os.MkdirAll(filepath.Dir(app.path(name)), 0o750); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(app.path(name), []byte(strings.Join(append(src, "-- name: Broken")[:1], "")), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	cfg := packages{Records: []recordPackage{{Package: "domain", Output: "domain/records.gen.go"}}}
	for _, name := range []string{"domain/queries.sql", "domain/orders.queries.sql", "db/migrate/1_index.queries.sql", "db/old/20270102120000_index.queries.sql", "vendor/a/queries.sql", ".tools/queries.sql", "other/go.mod", "other/queries.sql", "db/seeds.sql"} {
		write(name)
	}
	write("empty/queries.sql", " \n")
	write("old/grail.json")
	write("old/queries.sql")
	write("_old/queries.sql")
	if err := app.checkUnlisted(cfg); err != nil {
		t.Fatal(err)
	}
	write("domain/reports/daily.queries.sql")
	write("domain/reports/queries.sql")
	write("web-tools/queries.sql")
	write("web/queries.sql")
	write("cmd/seed/queries.sql")
	write("cmd/seed/main.go", "package main")
	err := app.checkUnlisted(cfg)
	if err == nil {
		t.Fatal("left out queries without a word")
	}
	for _, want := range []string{
		"Create grail.json with these records",
		`{"package": "domain", "output": "domain/records.gen.go"}`,
		`{"package": "main", "output": "cmd/seed/queries.gen.go", "tables": []}`,
		"web/queries.sql has to move",
		`{"package": "reports", "output": "domain/reports/queries.gen.go", "tables": []}`,
		`{"package": "PACKAGE", "output": "web-tools/queries.gen.go", "tables": []}`,
	} {
		if strings.Count(err.Error(), want) != 1 {
			t.Errorf("%v\nwant one %s", err, want)
		}
	}
}
