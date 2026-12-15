package migrate_test

import (
	"os"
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
	if err := r.Load(ctx, path); err == nil {
		t.Fatal("accepted failing snapshot")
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
