package migrate_test

import (
	"errors"
	"io/fs"
	"net/url"
	"os"
	"strings"
	"testing"
	"testing/fstest"

	"github.com/jackc/pgx/v5"
	"github.com/mbriggs/grail/internal/testcases"
	"github.com/mbriggs/grail/internal/testdb"
	"github.com/mbriggs/grail/migrate"
	migratepg "github.com/mbriggs/grail/migrate/pg"
	"github.com/mbriggs/grail/record/pg"
)

// The opt-in URL identifies a maintenance database. Each test owns its database.
func database(t *testing.T) (string, *pgx.Conn) {
	t.Helper()
	pool := testdb.Postgres(t)
	dbURL := pool.Config().ConnString()
	conn, err := pgx.Connect(t.Context(), dbURL)
	must(t, err)
	t.Cleanup(func() { testcases.CloseContext(t, conn) })
	return dbURL, conn
}
func TestCheckPostgres(t *testing.T) {
	raw, conn := database(t)
	t.Chdir(t.TempDir())
	ctx := t.Context()
	src := fstest.MapFS{"migrate/1_setup.sql": sql("CREATE TABLE items(id int)")}
	if err := migrate.Check(ctx, pg.Wrap(conn), nil); err == nil {
		t.Fatal("accepted missing embedded migrations")
	}
	pending := func(path string) {
		t.Helper()
		err := migrate.Check(ctx, pg.Wrap(conn), src)
		if !errors.Is(err, migrate.ErrPending) || !strings.Contains(err.Error(), path) {
			t.Fatalf("expected pending %s, got %v", path, err)
		}
	}
	pending("1_setup.sql")
	r := migrate.Runner{Connect: migratepg.Connect, URL: raw, Sources: []fs.FS{src}, Environment: "test"}
	must(t, r.Migrate(ctx))
	must(t, migrate.Check(ctx, pg.Wrap(conn), src))
	must(t, migrate.CheckEnvironment(ctx, pg.Wrap(conn), "test"))
	if err := migrate.CheckEnvironment(ctx, pg.Wrap(conn), ""); err == nil || !strings.Contains(err.Error(), `environment "test"`) {
		t.Fatal("ran on another environment's database", err)
	}
	must(t, os.MkdirAll("db/migrate", 0700))
	must(t, os.WriteFile("db/migrate/1_setup.sql", src["migrate/1_setup.sql"].Data, 0600))
	must(t, migrate.Check(ctx, pg.Wrap(conn), src))
	src["migrate/2_binary.sql"] = sql("SELECT 2")
	pending("2_binary.sql")
	delete(src, "migrate/2_binary.sql")
	must(t, os.WriteFile("db/migrate/3_checkout.sql", nil, 0600))
	must(t, migrate.Check(ctx, pg.Wrap(conn), src))
	must(t, conn.Close(ctx))
	if err := migrate.Check(ctx, pg.Wrap(conn), src); err == nil || errors.Is(err, migrate.ErrPending) {
		t.Fatalf("expected connection failure, got %v", err)
	}
}

func TestHistory(t *testing.T) {
	t.Parallel()
	ctx := t.Context()
	raw, conn := database(t)
	if strings.Contains(raw, "?") {
		raw += "&pool_max_conns=4"
	} else {
		raw += "?pool_max_conns=4"
	}
	files := fstest.MapFS{
		"003_posts.sql":      sql("CREATE TABLE posts(id int)" + split + "DROP TABLE posts"),
		"sub/001_people.sql": sql("CREATE TABLE people(id int)" + split + "DROP TABLE people"),
	}
	r := migrate.Runner{Connect: migratepg.Connect, URL: raw, Sources: []fs.FS{files}, Environment: "test"}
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
	r := migrate.Runner{Connect: migratepg.Connect, URL: raw, Sources: []fs.FS{files}}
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
	r := migrate.Runner{Connect: migratepg.Connect, URL: raw, Sources: []fs.FS{fstest.MapFS{"1_a.sql": sql("CREATE TABLE a(id int)")}}}
	if migrateErr := r.Migrate(ctx); !errors.Is(migrateErr, migrate.ErrLocked) {
		t.Fatalf("lock: %v", migrateErr)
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

func TestSnapshot(t *testing.T) {
	t.Parallel()
	ctx := t.Context()
	raw, conn := database(t)
	files := fstest.MapFS{
		"1_tags.sql":    sql("CREATE TABLE tags(id int); INSERT INTO tags VALUES(1)"),
		"2_pending.sql": sql("CREATE TABLE pending(id int)"),
		"3_fn.sql":      sql("CREATE FUNCTION n() RETURNS integer LANGUAGE plpgsql AS $$ BEGIN RETURN 42; END; $$"),
	}
	r := migrate.Runner{Connect: migratepg.Connect, URL: raw, Sources: []fs.FS{files}, Environment: "development"}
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

func TestMultipleDatabases(t *testing.T) {
	t.Parallel()
	ctx := t.Context()
	a, primary := database(t)
	b, archive := database(t)
	left := migrate.Runner{Connect: migratepg.Connect, URL: a, Sources: []fs.FS{fstest.MapFS{
		"1_first.sql": sql("CREATE TABLE people(id int)"),
		"3_last.sql":  sql("ALTER TABLE people ADD COLUMN email text"),
	}}}
	right := migrate.Runner{Connect: migratepg.Connect, URL: b, Sources: []fs.FS{fstest.MapFS{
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
	r := migrate.Runner{Connect: migratepg.Connect, URL: raw, Sources: []fs.FS{files}}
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
	r := migrate.Runner{Connect: migratepg.Connect, URL: raw}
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

// A database can put its own function before the built-in one, so this server claims
// to be an old one.
func TestOldPostgres(t *testing.T) {
	t.Parallel()
	ctx := t.Context()
	raw, conn := database(t)
	_, err := conn.Exec(ctx, "CREATE SCHEMA old; CREATE FUNCTION old.current_setting(text) RETURNS text LANGUAGE sql AS $$SELECT '170004'$$")
	must(t, err)
	old, err := url.Parse(raw)
	must(t, err)
	query := old.Query()
	query.Set("options", "-c search_path=old,pg_catalog")
	old.RawQuery = strings.ReplaceAll(query.Encode(), "+", "%20")
	r := migrate.Runner{Connect: migratepg.Connect, URL: old.String(), Sources: []fs.FS{fstest.MapFS{"1_a.sql": sql("CREATE TABLE public.a(id int)")}}}
	if err := r.Migrate(ctx); err == nil || err.Error() != "migrate: Grail needs PostgreSQL 18 or newer, and this server runs version 17" {
		t.Fatal(err)
	}
	var untouched bool
	must(t, conn.QueryRow(ctx, "SELECT to_regclass('public.schema_migrations') IS NULL").Scan(&untouched))
	if !untouched {
		t.Fatal("an old server was changed")
	}
}
