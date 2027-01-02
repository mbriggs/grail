package migrate_test

import (
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"testing/fstest"

	"github.com/mbriggs/grail/migrate"
	migratepg "github.com/mbriggs/grail/migrate/pg"
)

func TestPostgresMigrationSchedule(t *testing.T) {
	url, db := database(t)
	r := migrate.Runner{Connect: migratepg.Connect, URL: url}
	must(t, r.Initialize(t.Context()))
	migrationSchedule(t, r, func(history, mask, writes *int) error {
		return db.QueryRow(t.Context(), migrationState).Scan(history, mask, writes)
	})
}

func TestPostgresMigrationBoundary(t *testing.T) {
	t.Parallel()
	const header = "-- copied migration\n---- tern: disable-tx ----\n"

	ctx := t.Context()
	raw, conn := database(t)
	files := fstest.MapFS{"1_open.sql": sql(header + "BEGIN; CREATE TABLE unfinished(id int)")}
	r := migrate.Runner{Connect: migratepg.Connect, URL: raw, Sources: []fs.FS{files}}
	if err := r.Migrate(ctx); err == nil {
		t.Fatal("accepted an open transaction")
	}
	var clean bool
	must(t, conn.QueryRow(ctx, "SELECT to_regclass('unfinished') IS NULL AND NOT EXISTS (SELECT FROM schema_migrations)").Scan(&clean))
	if !clean {
		t.Fatal("partial migration")
	}
	files["1_open.sql"] = sql("CREATE TABLE notes AS SELECT $$first\n---- tern: disable-tx ----\nlast$$ AS body")
	must(t, r.Migrate(ctx))
	var body string
	must(t, conn.QueryRow(ctx, "SELECT body FROM notes").Scan(&body))
	if body != "first\n---- tern: disable-tx ----\nlast" {
		t.Fatal(body)
	}
}

func TestRoleAndRevert(t *testing.T) {
	t.Parallel()
	raw, db := database(t)
	ctx := t.Context()
	dir := t.TempDir()
	r := migrate.Runner{Connect: migratepg.Connect, URL: raw, Sources: []fs.FS{os.DirFS(dir)}}
	for i, name := range []string{"first", "second"} {
		body := "CREATE TABLE " + name + "(id int);" + split + "DROP TABLE " + name + ";"
		must(t, os.WriteFile(filepath.Join(dir, fmt.Sprintf("%d_%s.sql", i+1, name)), []byte(body), 0600))
	}
	must(t, r.Migrate(ctx))
	_, err := migrate.Revert(dir, 1, 2)
	must(t, err)
	must(t, r.Migrate(ctx))
	must(t, r.Rollback(ctx, 1))
	var ok bool
	must(t, db.QueryRow(ctx, "SELECT to_regclass('first') IS NOT NULL AND to_regclass('second') IS NOT NULL").Scan(&ok))
	if !ok {
		t.Fatal("tables missing")
	}
	for _, prefix := range []string{"", "---- tern: disable-tx ----\n"} {
		_, err = migrate.Create(dir, fmt.Sprintf("role_%d", len(prefix)), prefix+"SET ROLE pg_read_all_data;", "SELECT 1")
		must(t, err)
		must(t, r.Migrate(ctx))
		must(t, r.Check(ctx))
	}
}

func TestSeedCannotEscapeTransaction(t *testing.T) {
	raw, conn := database(t)
	r := migrate.Runner{Connect: migratepg.Connect, URL: raw}
	must(t, r.Migrate(t.Context()))
	if err := r.Seed(t.Context(), "ROLLBACK"); err == nil || !strings.Contains(err.Error(), "seed escaped its transaction") {
		t.Fatalf("escaped seed: %v", err)
	}
	var value int
	must(t, conn.QueryRow(t.Context(), "SELECT 1").Scan(&value))
	if value != 1 {
		t.Fatal(value)
	}
}

func TestPostgresCopiedMigrationHeaders(t *testing.T) {
	t.Parallel()
	url, _ := database(t)
	checkCopiedMigrationHeaders(t, migrate.Runner{Connect: migratepg.Connect, URL: url})
}

func TestPostgresMigrationProgress(t *testing.T) {
	t.Parallel()
	raw, _ := database(t)
	checkMigrationProgress(t, migrate.Runner{Connect: migratepg.Connect, URL: raw})
}

func TestPostgresMigrationNamesItsLineAndDetail(t *testing.T) {
	t.Parallel()
	ctx := t.Context()
	raw, conn := database(t)
	files := fstest.MapFS{"1_tables.sql": sql("CREATE TABLE owners(id int PRIMARY KEY); CREATE TABLE pets(owner_id int REFERENCES owners)")}
	r := migrate.Runner{Connect: migratepg.Connect, URL: raw, Sources: []fs.FS{files}}
	must(t, r.Migrate(ctx))

	files["2_drop.sql"] = sql("DROP TABLE owners")
	refused, ok := errors.AsType[*migrate.ScriptError](r.Migrate(ctx))
	if !ok || !strings.Contains(refused.Detail, "pets_owner_id_fkey") {
		t.Fatalf("no detail: %+v", refused)
	}

	// A character takes more than one byte, and the statement starts below a blank line.
	files["2_drop.sql"] = sql("\n-- Größe ✓\nSELECT 1;\nSELECT missing;\n---- create above / drop below ----\n\nSELECT gone;\n")
	if err := r.Migrate(ctx); err == nil || !strings.Contains(err.Error(), "up 2_drop.sql: line 4: ") {
		t.Fatal(err)
	}
	files["2_drop.sql"] = sql("\nSELECT 1;\n---- create above / drop below ----\n\nSELECT gone;\n")
	must(t, r.Migrate(ctx))
	if err := r.Rollback(ctx, 1); err == nil || !strings.Contains(err.Error(), "down 2_drop.sql: line 5: ") {
		t.Fatal(err)
	}

	// The detail of a broken constraint holds values of rows.
	_, err := conn.Exec(ctx, "INSERT INTO owners VALUES(4711)")
	must(t, err)
	files["3_again.sql"] = sql("INSERT INTO owners VALUES(4711)")
	err = r.Migrate(ctx)
	if refused, ok = errors.AsType[*migrate.ScriptError](err); !ok || !strings.Contains(refused.Detail, "4711") || strings.Contains(err.Error(), "4711") {
		t.Fatalf("%v, %+v", err, refused)
	}
}
