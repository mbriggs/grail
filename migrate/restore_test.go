package migrate_test

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/mbriggs/grail/migrate"
)

func TestRestorePreflight(t *testing.T) {
	t.Parallel()
	ctx := t.Context()
	raw, conn := database(t)
	r := migrate.Runner{URL: raw, Environment: "test"}
	path := t.TempDir() + "/schema.sql"
	must(t, os.WriteFile(path, []byte("CREATE TABLE loaded(id int)"), 0600))
	exec := func(stmt string) {
		t.Helper()
		_, err := conn.Exec(ctx, stmt)
		must(t, err)
	}
	assertUntouched := func() {
		t.Helper()
		var pristine bool
		must(t, conn.QueryRow(ctx, `SELECT to_regclass('loaded') IS NULL
			AND to_regclass('public.schema_migrations') IS NULL
			AND to_regclass('public.grail_metadata') IS NULL`).Scan(&pristine))
		if !pristine {
			t.Fatal("failed restore left schema or bookkeeping behind")
		}
	}
	for _, ddl := range []string{
		"CREATE TABLE existing.items AS SELECT 42 AS id",
		"CREATE VIEW existing.items AS SELECT 42 AS id",
		"CREATE SEQUENCE existing.items",
	} {
		exec("CREATE SCHEMA existing; " + ddl)
		if err := r.Load(ctx, path); err == nil || !strings.Contains(err.Error(), "already initialized") {
			t.Fatalf("%s: restore returned %v", ddl, err)
		}
		assertUntouched()
		exec("DROP SCHEMA existing CASCADE")
	}
	must(t, os.WriteFile(path, []byte("CREATE TABLE loaded(id int); SELECT 1/0"), 0600))
	if err := r.Load(ctx, path); err == nil || !strings.Contains(err.Error(), "SQLSTATE 22012") {
		t.Fatalf("expected division by zero, got %v", err)
	}
	assertUntouched()
}

func TestRestoreLiteralDash(t *testing.T) {
	t.Chdir(t.TempDir())
	raw, conn := database(t)
	r := migrate.Runner{URL: raw, Environment: "test"}
	must(t, os.WriteFile("-", []byte("CREATE TABLE loaded(id int)"), 0600))
	must(t, r.Load(t.Context(), "-"))
	_, err := conn.Exec(t.Context(), "SELECT * FROM loaded")
	must(t, err)
}

func TestSnapshotConnectionOptions(t *testing.T) {
	t.Parallel()
	ctx := t.Context()
	raw, conn := database(t)
	separator := "?"
	if strings.Contains(raw, "?") {
		separator = "&"
	}
	r := migrate.Runner{
		URL:         raw + separator + "options=-c%20grail.label%3Da+b%2Bc&application_name=grail%20tools",
		Environment: "test",
	}
	path := t.TempDir() + "/schema.sql"
	must(t, os.WriteFile(path, []byte(`CREATE TABLE options AS SELECT
		current_setting('grail.label') AS label, current_setting('application_name') AS app`), 0600))
	must(t, r.Load(ctx, path))
	var label, app string
	must(t, conn.QueryRow(ctx, "SELECT label, app FROM options").Scan(&label, &app))
	if label != "a+b+c" || app != "grail tools" {
		t.Fatalf("psql got label %q and application_name %q", label, app)
	}
	must(t, r.Dump(ctx, path))
}

func TestRestoreBookkeeping(t *testing.T) {
	t.Parallel()
	ctx := t.Context()
	const metadata = "CREATE TABLE grail_metadata(key text PRIMARY KEY,value text NOT NULL);"
	const versions = "CREATE TABLE schema_migrations(version text PRIMARY KEY); INSERT INTO schema_migrations VALUES "
	const hook = metadata + `
 CREATE FUNCTION interrupt() RETURNS trigger LANGUAGE plpgsql AS $$ BEGIN %s; RETURN NEW; END $$;
 CREATE TRIGGER stop BEFORE INSERT ON grail_metadata FOR EACH ROW EXECUTE FUNCTION interrupt()`
	for _, tc := range []struct{ name, ddl, want string }{
		{"conflict", metadata + "INSERT INTO grail_metadata VALUES('environment','production')", "environment"},
		{"trigger", fmt.Sprintf(hook, "RAISE EXCEPTION 'private-trigger-detail'"), "SQLSTATE P0001"},
		{"disconnect", fmt.Sprintf(hook, "PERFORM pg_terminate_backend(pg_backend_pid())"), "SQLSTATE 57P01"},
		{"aliases", versions + "('1'), ('01')", "migration version"},
		{"zero", versions + "('0')", "migration version"},
		{"invalid", versions + "('private-version-detail')", "SQLSTATE 22P02"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			raw, conn := database(t)
			r := migrate.Runner{URL: raw, Environment: "app's $env$ \\ staging"}
			path := t.TempDir() + "/schema.sql"
			load := func(body string) error {
				must(t, os.WriteFile(path, []byte("CREATE TABLE loaded(id int);\n"+body), 0600))
				return r.Load(ctx, path)
			}
			err := load(tc.ddl)
			if err == nil || !strings.Contains(err.Error(), tc.want) || strings.Contains(err.Error(), "private-") {
				t.Errorf("restore returned %v", err)
			}
			var clean bool
			must(t, conn.QueryRow(ctx, `SELECT to_regclass('loaded') IS NULL AND to_regclass('grail_metadata') IS NULL AND to_regclass('schema_migrations') IS NULL`).Scan(&clean))
			if !clean {
				t.Fatal("restore committed before validating metadata and versions")
			}
			must(t, load(versions+"('3')"))
			var env, version string
			must(t, conn.QueryRow(ctx, `SELECT value,version FROM grail_metadata CROSS JOIN schema_migrations WHERE key='environment'`).Scan(&env, &version))
			if env != r.Environment || version != "3" {
				t.Fatalf("retry got %q, %q", env, version)
			}
		})
	}
}

func TestSQLiteRestoreBookkeeping(t *testing.T) {
	t.Parallel()
	r := sqliteRunner(t, nil)
	path := t.TempDir() + "/schema.sql"
	for _, script := range []string{
		"CREATE TABLE grail_metadata(key TEXT PRIMARY KEY,value TEXT NOT NULL); INSERT INTO grail_metadata VALUES('environment','production')",
		"CREATE TABLE schema_migrations(version INTEGER PRIMARY KEY); INSERT INTO schema_migrations VALUES(0)",
		"CREATE TABLE grail_metadata(key TEXT PRIMARY KEY,value TEXT NOT NULL); CREATE TRIGGER stop BEFORE INSERT ON grail_metadata BEGIN SELECT RAISE(ABORT,'interrupted'); END;",
	} {
		must(t, os.WriteFile(path, []byte("CREATE TABLE loaded(id int);"+script), 0600))
		if err := r.Load(t.Context(), path); err == nil {
			t.Fatalf("accepted %s", script)
		}
		if n := sqliteInt(t, r, "SELECT count(*) FROM sqlite_schema WHERE name IN ('loaded','grail_metadata','schema_migrations')"); n != 0 {
			t.Fatal("partial restore", n)
		}
	}
	must(t, os.WriteFile(path, []byte("-- awaiting first migration\n"), 0600))
	must(t, r.Load(t.Context(), path))
	must(t, r.Check(t.Context()))
}

func TestRestoreLocation(t *testing.T) {
	raw, _ := database(t)
	path := filepath.Join(t.TempDir(), "private-project.sql")
	must(t, os.WriteFile(path, []byte("CREATE TABLE loaded(id int);\n-- comments\nCREATE TABLE loaded(private_field int);\n"), 0600))
	err := (migrate.Runner{URL: raw, Environment: "test"}).Load(t.Context(), path)
	if err == nil || !strings.Contains(err.Error(), "SQLSTATE 42P07") || !strings.Contains(err.Error(), "line 3") || strings.Contains(err.Error(), "private") {
		t.Fatal(err)
	}
}
