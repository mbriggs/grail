package migrate_test

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"strings"
	"testing"
	"testing/fstest"

	"github.com/jackc/pgx/v5"
	"github.com/mbriggs/grail/internal/testdb"
	"github.com/mbriggs/grail/migrate"
)

func must(t *testing.T, err error) {
	t.Helper()
	if err != nil {
		t.Fatal(err)
	}
}

// The opt-in URL identifies a maintenance database. Each test owns its database.
func database(t *testing.T) (string, *pgx.Conn) {
	t.Helper()
	pool := testdb.Postgres(t)
	dbURL := pool.Config().ConnString()
	conn, err := pgx.Connect(t.Context(), dbURL)
	must(t, err)
	t.Cleanup(func() { conn.Close(context.Background()) })
	return dbURL, conn
}
func sql(body string) *fstest.MapFile { return &fstest.MapFile{Data: []byte(body)} }

const split = "\n---- create above / drop below ----\n"

func TestCheckPostgres(t *testing.T) {
	raw, conn := database(t)
	t.Chdir(t.TempDir())
	ctx := t.Context()
	src := fstest.MapFS{"migrate/1_setup.sql": sql("CREATE TABLE items(id int)")}
	if err := migrate.CheckPostgres(ctx, conn, nil); err == nil {
		t.Fatal("accepted missing embedded migrations")
	}
	pending := func(path string) {
		t.Helper()
		err := migrate.CheckPostgres(ctx, conn, src)
		if !errors.Is(err, migrate.ErrPending) || !strings.Contains(err.Error(), path) {
			t.Fatalf("expected pending %s, got %v", path, err)
		}
	}
	pending("1_setup.sql")
	r := migrate.Runner{URL: raw, Sources: []fs.FS{src}, Environment: "test"}
	must(t, r.Migrate(ctx))
	must(t, migrate.CheckPostgres(ctx, conn, src))
	must(t, os.MkdirAll("db/migrate", 0755))
	must(t, os.WriteFile("db/migrate/1_setup.sql", src["migrate/1_setup.sql"].Data, 0600))
	must(t, migrate.CheckPostgres(ctx, conn, src))
	src["migrate/2_binary.sql"] = sql("SELECT 2")
	pending("2_binary.sql")
	delete(src, "migrate/2_binary.sql")
	must(t, os.WriteFile("db/migrate/3_checkout.sql", nil, 0600))
	must(t, migrate.CheckPostgres(ctx, conn, src))
	must(t, conn.Close(ctx))
	if err := migrate.CheckPostgres(ctx, conn, src); err == nil || errors.Is(err, migrate.ErrPending) {
		t.Fatalf("expected connection failure, got %v", err)
	}
}

func TestHistory(t *testing.T) {
	t.Parallel()
	ctx := t.Context()
	raw, conn := database(t)
	files := fstest.MapFS{
		"003_posts.sql":      sql("CREATE TABLE posts(id int)" + split + "DROP TABLE posts"),
		"sub/001_people.sql": sql("CREATE TABLE people(id int)" + split + "DROP TABLE people"),
	}
	r := migrate.Runner{URL: raw, Sources: []fs.FS{files}, Environment: "test"}
	history := func(want string) {
		t.Helper()
		var got string
		must(t, conn.QueryRow(ctx, "SELECT coalesce(string_agg(version,',' ORDER BY version::bigint),'') FROM schema_migrations").Scan(&got))
		if got != want {
			t.Fatalf("history %q, want %q", got, want)
		}
	}
	if !errors.Is(r.Check(ctx), migrate.ErrPending) {
		t.Fatal("missing pending error")
	}
	must(t, r.To(ctx, 1))
	history("1")
	must(t, r.Forward(ctx, 1))
	history("1,3")
	files["002_comments.blog.sql"] = sql("CREATE TABLE comments(id int)" + split + "DROP TABLE comments")
	must(t, r.Migrate(ctx))
	history("1,2,3")
	must(t, r.Redo(ctx, 2))
	history("1,2,3")
	must(t, r.Rollback(ctx, 1))
	history("1,2")
	must(t, r.Down(ctx, 1))
	history("2")
	must(t, r.Up(ctx, 1))
	must(t, r.Up(ctx, 1))
	history("1,2")
	must(t, r.To(ctx, 0))
	history("")
	r.Scope = "blog"
	must(t, r.Migrate(ctx))
	history("2")
	r.Scope = ""
	delete(files, "002_comments.blog.sql")
	status, err := r.Status(ctx)
	must(t, err)
	if len(status) != 3 || !status[1].Applied || status[1].Path != "" {
		t.Fatalf("missing file: %+v", status)
	}
	if r.Rollback(ctx, 1) == nil {
		t.Fatal("rolled through missing version")
	}
	if r.To(ctx, 999) == nil {
		t.Fatal("accepted missing target")
	}
	history("2")
}

func TestAtomicity(t *testing.T) {
	t.Parallel()
	ctx := t.Context()
	raw, conn := database(t)
	files := fstest.MapFS{
		"1_first.sql":  sql("CREATE TABLE first_table(id int)"),
		"2_broken.sql": sql("CREATE TABLE broken(id int); SELECT 1/0"),
		"3_last.sql":   sql("CREATE TABLE last_table(id int)"),
	}
	r := migrate.Runner{URL: raw, Sources: []fs.FS{files}}
	if r.Migrate(ctx) == nil {
		t.Fatal("expected failure")
	}
	var ok bool
	must(t, conn.QueryRow(ctx, `SELECT to_regclass('first_table') IS NOT NULL AND to_regclass('broken') IS NULL
 AND to_regclass('last_table') IS NULL AND (SELECT array_agg(version) FROM schema_migrations)=ARRAY['1']`).Scan(&ok))
	if !ok {
		t.Fatal("partial DDL, invalid history or continued after error")
	}
	if !errors.Is(r.Rollback(ctx, 1), migrate.ErrIrreversible) {
		t.Fatal("expected irreversible migration")
	}
	files["2_broken.sql"] = sql("---- tern: disable-tx ----\r\nCREATE INDEX CONCURRENTLY idx ON first_table(id)" + split + "DROP INDEX idx")
	must(t, r.Migrate(ctx))
	must(t, conn.QueryRow(ctx, "SELECT to_regclass('idx') IS NOT NULL").Scan(&ok))
	if !ok {
		t.Fatal("concurrent index missing")
	}
}

func TestLock(t *testing.T) {
	t.Parallel()
	ctx := t.Context()
	raw, conn := database(t)
	_, err := conn.Exec(ctx, "SELECT pg_advisory_lock(715230441995)")
	must(t, err)
	r := migrate.Runner{URL: raw, Sources: []fs.FS{fstest.MapFS{"1_a.sql": sql("CREATE TABLE a(id int)")}}}
	if err := r.Migrate(ctx); !errors.Is(err, migrate.ErrLocked) {
		t.Fatalf("lock: %v", err)
	}
	_, err = conn.Exec(ctx, "SELECT pg_advisory_unlock_all()")
	must(t, err)
	must(t, r.Migrate(ctx))
	var count int
	must(t, conn.QueryRow(ctx, "SELECT count(*) FROM schema_migrations").Scan(&count))
	if count != 1 {
		t.Fatalf("applied %d", count)
	}
}

func FuzzVersion(f *testing.F) {
	f.Add("2026_12_10")
	f.Add("001_test.sql")
	f.Fuzz(func(t *testing.T, s string) {
		v, err := migrate.ParseVersion(s)
		if err != nil {
			return
		}
		again, err := migrate.ParseVersion(fmt.Sprint(v))
		if err != nil || again != v || v < 0 {
			t.Errorf("invalid version %q -> %d", s, v)
		}
	})
}

func TestSnapshot(t *testing.T) {
	t.Parallel()
	ctx := t.Context()
	raw, conn := database(t)
	files := fstest.MapFS{
		"1_tags.sql":    sql("CREATE TABLE tags(id int); INSERT INTO tags VALUES(1)"),
		"2_pending.sql": sql("CREATE TABLE pending(id int)"),
		"3_fn.sql":      sql("CREATE FUNCTION n() RETURNS integer LANGUAGE plpgsql AS $$ BEGIN RETURN 42; END; $$"),
	}
	r := migrate.Runner{URL: raw, Sources: []fs.FS{files}, Environment: "development"}
	must(t, r.Up(ctx, 1))
	must(t, r.Up(ctx, 3))
	_, err := conn.Exec(ctx, "INSERT INTO tags VALUES(2)")
	must(t, err)
	snapshot := t.TempDir() + "/schema.sql"
	must(t, r.Dump(ctx, snapshot))
	other, restored := database(t)
	r.URL = other
	r.Environment = "test"
	must(t, r.Load(ctx, snapshot))
	var ok bool
	must(t, restored.QueryRow(ctx, `SELECT n()=42 AND NOT EXISTS(SELECT FROM tags)
 AND (SELECT array_agg(version ORDER BY version) FROM schema_migrations)=ARRAY['1','3']
 AND (SELECT value FROM grail_metadata WHERE key='environment')='test'`).Scan(&ok))
	if !ok {
		t.Fatal("wrong versions, environment, schema or table data")
	}
	must(t, r.Migrate(ctx))
	must(t, restored.QueryRow(ctx, "SELECT to_regclass('pending') IS NOT NULL").Scan(&ok))
	if !ok {
		t.Fatal("skipped interleaved migration")
	}
}

func TestDiscovery(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	_, err := migrate.Create(dir, "posts", "SELECT 1", "SELECT 2")
	must(t, err)
	src := fstest.MapFS{"nested/01_people.sql": sql("SELECT 3" + split + "SELECT 4")}
	paths, err := migrate.Copy(dir, "blog", src)
	must(t, err)
	if len(paths) != 1 || !strings.HasSuffix(paths[0], "_people.blog.sql") {
		t.Fatalf("copy: %q", paths)
	}
	again, err := migrate.Copy(dir, "blog", src)
	must(t, err)
	if len(again) != 0 {
		t.Fatalf("recopied %v", again)
	}
	for _, name := range []string{"01_other.sql", "2_people.sql", "2_Invalid.sql", "99991231000000_future.sql", "10000000000001_invalid.sql"} {
		src[name] = sql("SELECT 1")
		if _, err := migrate.Copy(t.TempDir(), "other", src); err == nil {
			t.Errorf("accepted %s", name)
		}
		delete(src, name)
	}
}

func TestMultipleDatabases(t *testing.T) {
	t.Parallel()
	ctx := t.Context()
	a, primary := database(t)
	b, archive := database(t)
	left := migrate.Runner{URL: a, Sources: []fs.FS{fstest.MapFS{
		"1_first.sql": sql("CREATE TABLE people(id int)"),
		"3_last.sql":  sql("ALTER TABLE people ADD COLUMN email text"),
	}}}
	right := migrate.Runner{URL: b, Sources: []fs.FS{fstest.MapFS{
		"2_first.sql": sql("SELECT 1/0"),
	}}}
	if migrate.MigrateAll(ctx, left, right) == nil {
		t.Fatal("expected archive failure")
	}
	var ok bool
	must(t, primary.QueryRow(ctx, "SELECT array_agg(version)=ARRAY['1'] FROM schema_migrations").Scan(&ok))
	if !ok {
		t.Fatal("primary advanced beyond failed archive version")
	}
	must(t, archive.QueryRow(ctx, "SELECT count(*)=0 FROM schema_migrations").Scan(&ok))
	if !ok {
		t.Fatal("archive recorded failed migration")
	}
}

func TestEmptySQLCannotChangeHistory(t *testing.T) {
	t.Parallel()
	ctx := t.Context()
	raw, conn := database(t)
	files := fstest.MapFS{"1_blank.sql": sql("SELECT 1" + split + "-- irreversible")}
	r := migrate.Runner{URL: raw, Sources: []fs.FS{files}}
	must(t, r.Migrate(ctx))
	if !errors.Is(r.Down(ctx, 1), migrate.ErrIrreversible) {
		t.Fatal("comment-only rollback changed history")
	}
	files["2_todo.sql"] = sql("/* TODO */")
	if r.Migrate(ctx) == nil {
		t.Fatal("comment-only up recorded")
	}
	var ok bool
	must(t, conn.QueryRow(ctx, "SELECT array_agg(version)=ARRAY['1'] FROM schema_migrations").Scan(&ok))
	if !ok {
		t.Fatal("empty SQL changed history")
	}
}

func TestMigrationIsolation(t *testing.T) {
	t.Parallel()
	ctx := t.Context()
	raw, conn := database(t)
	r := migrate.Runner{URL: raw}
	must(t, r.Migrate(ctx))
	checkFresh := func() {
		t.Helper()
		var fresh bool
		must(t, conn.QueryRow(ctx, "SELECT to_regclass('public.schema_migrations') IS NULL AND to_regclass('public.grail_metadata') IS NULL").Scan(&fresh))
		if !fresh {
			t.Error("no-op or failed plan initialized database")
		}
	}
	checkFresh()
	r.Sources = []fs.FS{fstest.MapFS{"1_change.sql": sql("CREATE SCHEMA analytics; SET search_path=analytics"), "2_create.sql": sql("CREATE TABLE items(id int)")}}
	if !errors.Is(migrate.MigrateAll(ctx, r, r), migrate.ErrLocked) {
		t.Fatal("expected second lock to fail")
	}
	checkFresh()
	must(t, r.Migrate(ctx))
	var ok bool
	must(t, conn.QueryRow(ctx, "SELECT to_regclass('public.items') IS NOT NULL").Scan(&ok))
	if !ok {
		t.Fatal("search_path leaked to second migration")
	}
}
