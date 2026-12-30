package testdb

import (
	"context"
	"crypto/rand"
	"io/fs"
	"net/url"
	"os"
	"strings"
	"sync"
	"testing"
	"testing/fstest"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
)

// uniqueMigrations share no template with another test.
func uniqueMigrations(sql string) fs.FS {
	return fstest.MapFS{"1_items.sql": {Data: []byte("-- +migrate Up\n-- " + rand.Text() + "\nCREATE TABLE items (id bigserial PRIMARY KEY, stamp timestamptz);\nINSERT INTO items (stamp) VALUES (clock_timestamp());\n" + sql)}}
}

// templateServer returns a URL for a new role that can only create databases, as an
// application's tests use, so that no other test sees its templates.
func templateServer(t *testing.T) (string, *pgx.Conn) {
	t.Helper()
	raw := os.Getenv("GRAIL_TEST_URL")
	if raw == "" {
		t.Skip("set GRAIL_TEST_URL for PostgreSQL integration tests")
	}
	conn, err := pgx.Connect(t.Context(), raw)
	if err != nil {
		t.Fatal(err)
	}
	role, password := "grail_role_"+strings.ToLower(rand.Text()), rand.Text()
	t.Cleanup(func() { removeRole(t, conn, role) })
	if _, err = conn.Exec(t.Context(), "CREATE ROLE "+role+" LOGIN CREATEDB PASSWORD '"+password+"'"); err != nil {
		t.Fatal(err)
	}
	u, err := url.Parse(raw)
	if err != nil {
		t.Fatal(err)
	}
	u.User = url.UserPassword(role, password)
	return u.String(), conn
}

func removeRole(t *testing.T, conn *pgx.Conn, role string) {
	t.Helper()
	ctx := context.WithoutCancel(t.Context())
	rows, err := conn.Query(ctx, "SELECT datname FROM pg_database WHERE datdba = (SELECT oid FROM pg_roles WHERE rolname=$1)", role)
	if err != nil {
		t.Error(err)
	}
	names, err := pgx.CollectRows(rows, pgx.RowTo[string])
	if err != nil {
		t.Error(err)
	}
	for _, name := range names {
		if _, err := conn.Exec(ctx, dropTemplate(name)); err != nil {
			t.Error(err)
		}
	}
	if _, err := conn.Exec(ctx, "DROP ROLE IF EXISTS "+role); err != nil {
		t.Error(err)
	}
	if err := closeAdmin(ctx, conn); err != nil {
		t.Error(err)
	}
}

// anotherProcess prepares a template with a lock of its own. The function it returns ends the
// process. The name is empty if each test must migrate.
func anotherProcess(t *testing.T, raw string, sources fs.FS) (string, func()) {
	t.Helper()
	name, end, err := tryProcess(t, raw, sources, time.Minute)
	if err != nil {
		t.Fatal(err)
	}
	return name, end
}

func tryProcess(t *testing.T, raw string, sources fs.FS, patience time.Duration) (string, func(), error) {
	t.Helper()
	base, server, key := templateParts(t, raw, sources)
	ctx, cancel := context.WithTimeout(t.Context(), patience)
	defer cancel()
	var other applicationTemplate
	err := other.prepare(ctx, server, base, key, []fs.FS{sources})
	end := sync.OnceFunc(func() {
		if other.lock == nil {
			return
		}
		if closeErr := closeAdmin(context.WithoutCancel(t.Context()), other.lock); closeErr != nil {
			t.Error(closeErr)
		}
	})
	t.Cleanup(end)
	return other.name, end, err
}

func templateParts(t *testing.T, raw string, sources fs.FS) (*url.URL, *pgx.ConnConfig, string) {
	t.Helper()
	base, err := parseBaseURL(raw)
	if err != nil {
		t.Fatal(err)
	}
	config, err := pgxpool.ParseConfig(raw)
	if err != nil {
		t.Fatal(err)
	}
	key, err := sourcesKey([]fs.FS{sources})
	if err != nil {
		t.Fatal(err)
	}
	return base, config.ConnConfig, key
}

func databaseExists(t *testing.T, conn *pgx.Conn, name string) (exists bool) {
	t.Helper()
	if err := conn.QueryRow(t.Context(), "SELECT EXISTS (SELECT FROM pg_database WHERE datname=$1)", name).Scan(&exists); err != nil {
		t.Fatal(err)
	}
	return exists
}

func TestCopies(t *testing.T) {
	raw, _ := templateServer(t)
	t.Cleanup(closeTemplates)
	sources := uniqueMigrations("")
	stamps := map[string]bool{}
	for range 3 {
		db := Fresh(t, raw, sources)
		var stamp string
		var count, next int
		if err := db.QueryRow(t.Context(), "SELECT min(stamp)::text, count(*), nextval('items_id_seq') FROM items").Scan(&stamp, &count, &next); err != nil || count != 1 || next != 2 {
			t.Fatal("found another test's changes", count, next, err)
		}
		stamps[stamp] = true
		if _, err := db.Exec(t.Context(), "INSERT INTO items DEFAULT VALUES; ALTER TABLE items ADD extra int; ANALYZE items"); err != nil {
			t.Fatal(err)
		}
	}
	if len(stamps) != 1 {
		t.Error("migrated for each test", stamps)
	}
}

// Another role can't copy this one's template, even if only the environment names the role.
func TestCopiesForEachRole(t *testing.T) {
	sources := uniqueMigrations("")
	for range 2 {
		raw, _ := templateServer(t)
		t.Cleanup(closeTemplates)
		u, err := url.Parse(raw)
		if err != nil {
			t.Fatal(err)
		}
		role := u.User.Username()
		password, _ := u.User.Password()
		t.Setenv("PGUSER", role)
		t.Setenv("PGPASSWORD", password)
		u.User = nil
		var user string
		if err := Fresh(t, u.String(), sources).QueryRow(t.Context(), "SELECT current_user FROM items").Scan(&user); err != nil || user != role {
			t.Error(user, role, err)
		}
	}
}

func TestTemplateRace(t *testing.T) {
	raw, _ := templateServer(t)
	sources := uniqueMigrations("SELECT pg_sleep(0.1);")
	names := make([]string, 4)
	var wait sync.WaitGroup
	for i := range names {
		wait.Go(func() {
			name, _, err := tryProcess(t, raw, sources, time.Minute)
			if err != nil {
				t.Error(err)
			}
			names[i] = name
		})
	}
	wait.Wait()
	for _, name := range names {
		if name == "" || name != names[0] {
			t.Error("processes don't share a template", names)
		}
	}
}

// A template stays while a process uses it. Once nothing does, even because the process was
// killed, newer ones replace it.
func TestTemplateRemoval(t *testing.T) {
	raw, conn := templateServer(t)
	name, end := anotherProcess(t, raw, uniqueMigrations(""))
	latest := uniqueMigrations("")
	for i := range spareTemplates + 1 {
		sources := uniqueMigrations("")
		if i == spareTemplates {
			sources = latest
		}
		_, endOther := anotherProcess(t, raw, sources)
		endOther()
	}
	if !databaseExists(t, conn, name) {
		t.Error("removed an old template in use")
	}
	end()
	anotherProcess(t, raw, latest) // It makes nothing new, but tidies up too.
	if databaseExists(t, conn, name) {
		t.Error("kept an old template that nothing uses")
	}
}

func TestTemplateInterrupted(t *testing.T) {
	raw, conn := templateServer(t)
	sources := uniqueMigrations("")
	name, end := anotherProcess(t, raw, sources)
	end()
	// What a killed process leaves while it migrates.
	owner, err := pgx.Connect(t.Context(), raw)
	if err != nil {
		t.Fatal(err)
	}
	for _, sql := range []string{dropTemplate(name), "CREATE DATABASE " + pgx.Identifier{name + unfinished}.Sanitize()} {
		if _, err := owner.Exec(t.Context(), sql); err != nil {
			t.Error(err)
		}
	}
	if err := closeAdmin(t.Context(), owner); err != nil {
		t.Fatal(err)
	}
	anotherProcess(t, raw, sources)
	if !databaseExists(t, conn, name) || databaseExists(t, conn, name+unfinished) {
		t.Error("didn't replace the unfinished template")
	}
}

// A copy lacks what belongs to the database itself, so these migrations run for each test.
func TestTemplateDatabaseSettings(t *testing.T) {
	raw, _ := templateServer(t)
	t.Cleanup(closeTemplates)
	alter := func(change string) fs.FS {
		return uniqueMigrations("DO $$ BEGIN EXECUTE format('" + change + "', current_database()); END $$;")
	}
	timeout := alter("ALTER DATABASE %I SET statement_timeout = ''77s''")
	for _, sources := range []fs.FS{timeout, alter("ALTER DATABASE %I CONNECTION LIMIT 9"), alter("REVOKE CONNECT ON DATABASE %I FROM PUBLIC")} {
		if name, _ := anotherProcess(t, raw, sources); name != "" {
			t.Error("kept a template whose copies lack something")
		}
	}
	var got string
	if err := Fresh(t, raw, timeout).QueryRow(t.Context(), "SHOW statement_timeout").Scan(&got); err != nil || got != "77s" {
		t.Error(got, err)
	}
}

func TestTemplateFailure(t *testing.T) {
	raw, conn := templateServer(t)
	for sql, patience := range map[string]time.Duration{"SELECT nonsense;": time.Minute, "SELECT pg_sleep(60);": 2 * time.Second} {
		sources := uniqueMigrations(sql)
		if _, _, err := tryProcess(t, raw, sources, patience); err == nil {
			t.Error("finished", sql)
		}
		_, server, key := templateParts(t, raw, sources)
		_, name := templateName(server, key)
		if databaseExists(t, conn, name) || databaseExists(t, conn, name+unfinished) {
			t.Error("left a broken template after", sql)
		}
	}
}
