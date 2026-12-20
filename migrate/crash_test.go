package migrate_test

import (
	"bytes"
	"context"
	"database/sql/driver"
	"io"
	"io/fs"
	"os"
	"testing"
	"testing/fstest"

	"github.com/mbriggs/grail/internal/sqlitefile"
	"github.com/mbriggs/grail/internal/testcases"
	"github.com/mbriggs/grail/migrate"
	"modernc.org/sqlite"
)

func TestSQLiteMigrationCrash(t *testing.T) {
	if path := os.Getenv("GRAIL_KILL_SQLITE_MIGRATION"); path != "" {
		r := migrate.Runner{SQLitePath: path, Environment: "test"}
		// Only the re-executed child registers a process-global function.
		must(t, sqlite.RegisterScalarFunction("migration_checkpoint", 0,
			func(_ *sqlite.FunctionContext, _ []driver.Value) (driver.Value, error) {
				return nil, testcases.AwaitKill(t.Context())
			}))
		crashMigration(t, r, "SELECT migration_checkpoint();")
		return
	}
	for _, phase := range []string{"inside", "committed"} {
		t.Run(phase, func(t *testing.T) {
			r := sqliteRunner(t, nil)
			must(t, testcases.KillChild(t.Context(), "TestSQLiteMigrationCrash",
				"GRAIL_KILL_SQLITE_MIGRATION="+r.SQLitePath, "GRAIL_STOP_MIGRATION_AT="+phase))
			db, err := sqlitefile.OpenExisting(r.SQLitePath, false)
			must(t, err)
			defer testcases.Close(t, db)
			verifyMigrationRestart(t, r, phase, func(dest ...any) error {
				return db.QueryRowContext(t.Context(), restartState).Scan(dest...)
			})
		})
	}
}

func restartSources(barrier string) []fs.FS {
	return []fs.FS{fstest.MapFS{
		"1_start.sql":  sql("CREATE TABLE carried(id INTEGER PRIMARY KEY); INSERT INTO carried VALUES (1);"),
		"2_change.sql": sql("INSERT INTO carried VALUES (2); " + barrier),
		"3_finish.sql": sql("INSERT INTO carried VALUES (3);"),
	}}
}

type migrationProgress struct{ ctx context.Context } //nolint:containedctx // The progress callback waits at the child process checkpoint.

func (p migrationProgress) Write(b []byte) (int, error) {
	if bytes.Contains(b, []byte("2_change.sql")) {
		return 0, testcases.AwaitKill(p.ctx)
	}
	return len(b), nil
}

func crashMigration(t *testing.T, r migrate.Runner, barrier string) {
	t.Helper()
	r.Progress = io.Discard
	if os.Getenv("GRAIL_STOP_MIGRATION_AT") == "committed" {
		barrier = ""
		r.Progress = migrationProgress{t.Context()}
	}
	r.Sources = restartSources(barrier)
	t.Fatalf("migration returned before process kill: %v", r.Migrate(t.Context()))
}

// Inspect the actual rows and the runner's journal before any repair runs.
// Each replayed INSERT would hit a primary key, so a retry cannot mask a
// missing journal entry by silently applying the same migration twice.
const restartState = `SELECT count(*), sum(id),
    (SELECT count(*) FROM schema_migrations),
    (SELECT sum(CAST(version AS INTEGER)) FROM schema_migrations) FROM carried`

func verifyMigrationRestart(t *testing.T, r migrate.Runner, phase string, read func(...any) error) {
	t.Helper()
	check := func(n int) {
		t.Helper()
		var count, sum, versions, total int
		must(t, read(&count, &sum, &versions, &total))
		want := n * (n + 1) / 2
		if count != n || sum != want || versions != n || total != want {
			t.Fatalf("rows (%d, %d) and history (%d, %d), want (%d, %d) each", count, sum, versions, total, n, want)
		}
	}
	if phase == "committed" {
		check(2)
	} else {
		check(1)
	}
	r.Sources = restartSources("")
	r.Progress = io.Discard
	for range 2 {
		must(t, r.Migrate(t.Context()))
		must(t, r.Check(t.Context()))
		check(3)
	}
}
