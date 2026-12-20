package main

import (
	"slices"
	"strings"
	"testing"
)

// Check transitive imports so a shared policy cannot pull in another driver.
func TestDriverDependencies(t *testing.T) {
	t.Run("query-descriptions", func(t *testing.T) {
		// SQLite statement inspection uses the driver's libc bindings.
		for _, b := range []*packageGraph{&standard, &sqliteOnly} {
			for name, pkg := range b.list(t) {
				if name != "cmd/grail" && slices.Contains(pkg.Deps, modulePrefix+"internal/querydescribe") {
					t.Errorf("%s depends on internal/querydescribe with tags %q", name, b.tags)
				}
			}
		}
	})
	const pgx = "github.com/jackc/pgx"
	t.Run("sqlite-records", func(t *testing.T) {
		standard.exclude(t, pgx, "record/core", "record/sqlite", "examples/sqlite/inventory")
	})
	t.Run("sqlite-apps", func(t *testing.T) {
		sqliteOnly.exclude(t, pgx, "cable", "cache", "job", "mailbox", "mailer/deliveries", "migrate", "schema", "schema/sqlite")
		// Follow the application and command roots. Test helpers also use the
		// PostgreSQL fixtures, and must never be reachable from these roots.
		sqliteOnly.exclude(t, pgx, "examples/sqlite", "examples/campfire")
		for name := range sqliteOnly.list(t) {
			if strings.HasPrefix(name, "examples/campfire/cmd/") || strings.HasPrefix(name, "examples/sqlite/cmd/") {
				sqliteOnly.exclude(t, pgx, name)
			}
		}
	})
	t.Run("postgres", func(t *testing.T) {
		standard.exclude(t, "modernc.org/sqlite", "record/core", "record", "job", "examples/store")
	})
	t.Run("job", func(t *testing.T) {
		standard.exclude(t, modulePrefix+"record/sqlite", "job")
	})
}

func (b *packageGraph) exclude(t *testing.T, dependency string, roots ...string) {
	t.Helper()
	packages := b.list(t)
	for _, root := range roots {
		pkg, ok := packages[root]
		if !ok {
			t.Errorf("%s missing from build with tags %q", root, b.tags)
			continue
		}
		for _, dep := range pkg.Deps {
			if dep == dependency || strings.HasPrefix(dep, dependency+"/") {
				t.Errorf("%s imports %s with tags %q", root, dep, b.tags)
				break
			}
		}
	}
}
