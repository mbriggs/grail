package migrate_test

import (
	"io/fs"
	"path/filepath"
	"strings"
	"testing"
	"testing/fstest"

	"github.com/mbriggs/grail/migrate"
	migratepg "github.com/mbriggs/grail/migrate/pg"
)

func TestEnvironmentPreflight(t *testing.T) {
	t.Parallel()
	ctx := t.Context()
	a, primary := database(t)
	b, archive := database(t)
	pending := []fs.FS{fstest.MapFS{"1_people.sql": sql("CREATE TABLE people(id int)")}}
	left := migrate.Runner{Connect: migratepg.Connect, URL: a, Environment: "test", Sources: pending}
	right := migrate.Runner{Connect: migratepg.Connect, URL: b, Environment: "test", Sources: pending}
	_, err := archive.Exec(ctx, `CREATE TABLE grail_metadata(key text PRIMARY KEY,value text NOT NULL);
 INSERT INTO grail_metadata VALUES('environment','production')`)
	must(t, err)
	snapshot := filepath.Join(t.TempDir(), "unwritten.sql")
	for _, run := range []func() error{
		func() error { return migrate.MigrateAll(ctx, left, right) },
		func() error { return migrate.MigrateAll(ctx, right, left) },
		func() error { return right.Initialize(ctx) },
		func() error { return right.Dump(ctx, snapshot) },
		func() error { return right.Load(ctx, snapshot) },
		func() error { _, err := right.RefreshSnapshot(ctx, snapshot); return err },
	} {
		if err := run(); err == nil || !strings.Contains(err.Error(), "production") {
			t.Fatalf("expected environment refusal, got %v", err)
		}
		var clean bool
		must(t, primary.QueryRow(ctx, `SELECT to_regclass('public.schema_migrations') IS NULL AND
 to_regclass('public.grail_metadata') IS NULL AND to_regclass('public.people') IS NULL`).Scan(&clean))
		if !clean {
			t.Error("initialized first database before checking all environments")
		}
		must(t, archive.QueryRow(ctx, `SELECT to_regclass('public.schema_migrations') IS NULL AND
 to_regclass('public.people') IS NULL AND (SELECT value FROM grail_metadata WHERE key='environment')='production'`).Scan(&clean))
		if !clean {
			t.Error("wrote to database with mismatched environment")
		}
	}
	// A rejected run releases all locks and does not prevent a corrected run.
	right.Environment = "production"
	must(t, migrate.MigrateAll(ctx, left, right))
	must(t, left.Check(ctx))
	must(t, right.Check(ctx))
}

func TestInvalidRecordedVersions(t *testing.T) {
	t.Parallel()
	ctx := t.Context()
	raw, db := database(t)
	r := migrate.Runner{Connect: migratepg.Connect, URL: raw, Environment: "test", Sources: []fs.FS{fstest.MapFS{"2_pending.sql": sql("CREATE TABLE unexpected(id int)")}}}
	_, err := db.Exec(ctx, "CREATE TABLE schema_migrations(version text PRIMARY KEY)")
	must(t, err)
	for _, bad := range []string{"0", "-1", "001"} {
		t.Run(bad, func(t *testing.T) {
			_, err := db.Exec(ctx, "TRUNCATE schema_migrations")
			must(t, err)
			_, err = db.Exec(ctx, "INSERT INTO schema_migrations VALUES ('1'),($1)", bad)
			must(t, err)
			if _, err := r.Status(ctx); err == nil {
				t.Error("reported invalid migration history as valid")
			}
			if err := r.Migrate(ctx); err == nil {
				t.Error("migrated invalid history")
			}
			var clean bool
			must(t, db.QueryRow(ctx, "SELECT to_regclass('public.grail_metadata') IS NULL AND to_regclass('public.unexpected') IS NULL").Scan(&clean))
			if !clean {
				t.Fatal("wrote to invalid history")
			}
		})
	}
}

func TestPostgresTargetGap(t *testing.T) {
	t.Parallel()
	url, _ := database(t)
	checkTargetGap(t, migrate.Runner{Connect: migratepg.Connect, URL: url})
}
