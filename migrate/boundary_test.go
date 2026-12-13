package migrate_test

import (
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"testing"
	"testing/fstest"

	"grail/migrate"
)

func TestMigrationBoundaries(t *testing.T) {
	t.Parallel()
	const header = "-- copied migration\n---- tern: disable-tx ----\n"
	t.Run("postgres", func(t *testing.T) {
		ctx := t.Context()
		raw, conn := database(t)
		files := fstest.MapFS{"1_open.sql": sql(header + "BEGIN; CREATE TABLE unfinished(id int)")}
		r := migrate.Runner{URL: raw, Sources: []fs.FS{files}}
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
	})
	t.Run("sqlite", func(t *testing.T) {
		files := fstest.MapFS{"1_bad.sql": sql(header + "INSERT INTO missing VALUES (1)")}
		r := sqliteRunner(t, files)
		if err := r.Migrate(t.Context()); err == nil {
			t.Fatal("accepted missing table")
		}
		if n := sqliteInt(t, r, "SELECT count(*) FROM sqlite_schema WHERE name IN ('schema_migrations','grail_metadata')"); n != 0 {
			t.Fatal("initialized after failure", n)
		}
		files["1_bad.sql"] = sql(header + "VACUUM")
		must(t, r.Migrate(t.Context()))
		must(t, r.Check(t.Context()))
	})
	t.Run("snapshot", func(t *testing.T) {
		files := fstest.MapFS{"1_view.sql": sql("CREATE VIEW answer AS SELECT 42 AS n -- trailing comment\n;")}
		r := sqliteRunner(t, files)
		must(t, r.Migrate(t.Context()))
		path := filepath.Join(t.TempDir(), "schema.sql")
		must(t, r.Dump(t.Context(), path))
		copy := sqliteRunner(t, files)
		must(t, copy.Load(t.Context(), path))
		if n := sqliteInt(t, copy, "SELECT n FROM answer"); n != 42 {
			t.Fatal(n)
		}
	})
}

func TestRoleAndRevert(t *testing.T) {
	t.Parallel()
	raw, db := database(t)
	ctx := t.Context()
	dir := t.TempDir()
	r := migrate.Runner{URL: raw, Sources: []fs.FS{os.DirFS(dir)}}
	for i, name := range []string{"first", "second"} {
		body := "CREATE TABLE " + name + "(id int);" + split + "DROP TABLE " + name + ";"
		must(t, os.WriteFile(filepath.Join(dir, fmt.Sprintf("%d_%s.sql", i+1, name)), []byte(body), 0644))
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
