package checks

import (
	"strings"
	"testing"
)

// Check transitive imports so a shared policy cannot pull in another driver.
func TestDriverDependencies(t *testing.T) {
	t.Run("app-test-helpers", func(t *testing.T) {
		// Generated apps import these helpers. Keep Grail's own verification
		// dependencies out of the generated application's module graph.
		for _, dep := range []string{modulePrefix + "internal/testcases", "go.uber.org/goleak"} {
			standard.exclude(t, dep, "testdb", "testdb/pg", "web/webtest", "web/browsertest", "job/jobtest", "actioncable/cabletest")
		}
		// Web renders views and checks templates, database fixtures do neither.
		standard.exclude(t, modulePrefix+"internal/lint", "testdb")
	})
	t.Run("runtime", func(t *testing.T) {
		for _, dep := range []string{modulePrefix + "internal/lint", "go/types"} {
			standard.exclude(t, dep, "web", "mailer")
		}
		standard.exclude(t, modulePrefix+"web", "mailbox")
		for _, dep := range []string{"github.com/jackc/pgx/v5", "modernc.org/sqlite", modulePrefix + "record"} {
			standard.exclude(t, dep, "mailer")
		}
		for name := range standard.list(t) {
			if name != "cmd/grail" {
				// SQLite statement inspection uses the driver's libc bindings.
				standard.exclude(t, modulePrefix+"internal/querydescribe", name)
				if !strings.HasPrefix(name, "tools/") {
					standard.exclude(t, "golang.org/x/tools", name)
				}
			}
			if !strings.HasPrefix(name, "examples/") {
				standard.exclude(t, "github.com/yuin/goldmark", name)
				standard.exclude(t, "github.com/skip2/go-qrcode", name)
				standard.exclude(t, "github.com/mayahiro/go-webp", name)
			}
		}
	})
	const pgx = "github.com/jackc/pgx"
	t.Run("boundaries", func(t *testing.T) {
		standard.exclude(t, modulePrefix+"job/admin", "job")
		standard.exclude(t, pgx, "job/admin")
		standard.exclude(t, "modernc.org/sqlite", "job/admin")
		standard.exclude(t, modulePrefix+"record/pg", "record", "record/sqlite")
		standard.exclude(t, modulePrefix+"record/sqlite", "record")
		standard.exclude(t, modulePrefix+"record/sqlite", "record/pg")
	})
	t.Run("sqlite-records", func(t *testing.T) {
		standard.exclude(t, pgx, "record", "record/sqlite", "examples/sqlite/inventory")
	})
	t.Run("sqlite-apps", func(t *testing.T) {
		standard.exclude(t, pgx, "testdb", "cable", "oauth", "mcp", "cache", "job", "mailbox", "mailer/deliveries", "migrate", "schema", "schema/sqlite")
		// Follow the application and command roots. Test helpers also use the
		// PostgreSQL fixtures, and must never be reachable from these roots.
		standard.exclude(t, pgx, "examples/sqlite", "examples/campfire")
		for name := range standard.list(t) {
			if strings.HasPrefix(name, "examples/campfire/cmd/") || strings.HasPrefix(name, "examples/sqlite/cmd/") {
				standard.exclude(t, pgx, name)
			}
		}
	})
	t.Run("command", func(t *testing.T) {
		// Every application runs the command, and few of them serve agents.
		standard.exclude(t, "github.com/modelcontextprotocol/go-sdk", "cmd/grail")
	})
	t.Run("postgres", func(t *testing.T) {
		standard.exclude(t, "modernc.org/sqlite", "record", "record/pg", "job", "oauth", "mcp", "examples/store")
	})
}

func (b *packageGraph) exclude(t *testing.T, dependency string, roots ...string) {
	t.Helper()
	packages := b.list(t)
	for _, root := range roots {
		pkg, ok := packages[root]
		if !ok {
			t.Errorf("%s missing from build", root)
			continue
		}
		for _, dep := range pkg.Deps {
			if dep == dependency || strings.HasPrefix(dep, dependency+"/") {
				t.Errorf("%s imports %s", root, dep)
				break
			}
		}
	}
}
