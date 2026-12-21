package testlog

import (
	"strings"
	"testing"
)

// Check transitive imports so a shared policy cannot pull in another driver.
func TestDriverDependencies(t *testing.T) {
	t.Run("app-test-helpers", func(t *testing.T) {
		// Generated apps import these helpers. Keep Grail's own verification
		// dependencies out of the generated application's module graph.
		for _, b := range []*packageGraph{&standard, &sqliteOnly} {
			for _, dep := range []string{modulePrefix + "internal/testcases", "go.uber.org/goleak"} {
				b.exclude(t, dep, "testdb", "web/webtest")
			}
			// Web renders views and checks templates, database fixtures do neither.
			b.exclude(t, modulePrefix+"internal/lint", "testdb")
		}
	})
	t.Run("runtime", func(t *testing.T) {
		for _, b := range []*packageGraph{&standard, &sqliteOnly} {
			for name := range b.list(t) {
				if name != "cmd/grail" {
					// SQLite statement inspection uses the driver's libc bindings.
					b.exclude(t, modulePrefix+"internal/querydescribe", name)
					if !strings.HasPrefix(name, "tools/") {
						b.exclude(t, "golang.org/x/tools", name)
					}
				}
				if !strings.HasPrefix(name, "examples/") {
					b.exclude(t, "github.com/yuin/goldmark", name)
					b.exclude(t, "github.com/skip2/go-qrcode", name)
					b.exclude(t, "github.com/mayahiro/go-webp", name)
				}
			}
		}
	})
	const pgx = "github.com/jackc/pgx"
	t.Run("boundaries", func(t *testing.T) {
		for _, b := range []*packageGraph{&standard, &sqliteOnly} {
			b.exclude(t, modulePrefix+"job/admin", "job", "job/sqlite")
			b.exclude(t, modulePrefix+"record/pg", "record", "record/sqlite")
			b.exclude(t, modulePrefix+"record/sqlite", "record")
		}
		standard.exclude(t, modulePrefix+"record/sqlite", "record/pg")
	})
	t.Run("sqlite-records", func(t *testing.T) {
		standard.exclude(t, pgx, "record", "record/sqlite", "examples/sqlite/inventory")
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
		standard.exclude(t, "modernc.org/sqlite", "record", "record/pg", "job", "examples/store")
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
