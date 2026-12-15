package migrate_test

import (
	"io/fs"
	"path/filepath"
	"strings"
	"testing"
	"testing/fstest"

	"github.com/mbriggs/grail/migrate"
)

func TestEnvironmentPreflight(t *testing.T) {
	t.Parallel()
	ctx := t.Context()
	a, primary := database(t)
	b, archive := database(t)
	pending := []fs.FS{fstest.MapFS{"1_people.sql": sql("CREATE TABLE people(id int)")}}
	left := migrate.Runner{URL: a, Environment: "test", Sources: pending}
	right := migrate.Runner{URL: b, Environment: "test", Sources: pending}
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
	r := migrate.Runner{URL: raw, Environment: "test", Sources: []fs.FS{fstest.MapFS{"2_pending.sql": sql("CREATE TABLE unexpected(id int)")}}}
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

// A downward run stops before the target even when that version has
// never run. A subsequent upward run fills all older gaps.
func TestTargetGap(t *testing.T) {
	t.Parallel()
	ctx := t.Context()
	files := fstest.MapFS{
		"1_first.sql":  sql("CREATE TABLE first_item(id int)" + split + "DROP TABLE first_item"),
		"4_middle.sql": sql("CREATE TABLE middle_item(id int)" + split + "DROP TABLE middle_item"),
		"9_last.sql":   sql("CREATE TABLE last_item(id int)" + split + "DROP TABLE last_item"),
	}
	exercise := func(t *testing.T, r migrate.Runner) {
		must(t, r.Up(ctx, 9))
		for _, want := range [][]bool{{false, false, false}, {true, true, false}} {
			must(t, r.To(ctx, 4))
			got, err := r.Status(ctx)
			must(t, err)
			if len(got) != len(want) {
				t.Fatal(got)
			}
			for i, f := range got {
				if f.Applied != want[i] {
					t.Fatalf("after To(4) got %+v, want applied %v", got, want)
				}
			}
		}
	}
	t.Run("sqlite", func(t *testing.T) { exercise(t, sqliteRunner(t, files)) })
	t.Run("postgres", func(t *testing.T) {
		url, _ := database(t)
		exercise(t, migrate.Runner{URL: url, Sources: []fs.FS{files}})
	})
}
