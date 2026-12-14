package main

import (
	"context"
	"errors"
	"io/fs"
	"maps"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/jackc/pgx/v5/pgxpool"
	"grail/internal/testdb"
	"grail/job"
	"grail/migrate"
)

// Start with a genuinely fresh database in both cases. Rolling back the
// current schema would let a leftover function mask an install dependency.
func TestQueueInstall(t *testing.T) {
	for _, path := range []string{"fresh", "upgrade"} {
		t.Run(path, func(t *testing.T) {
			t.Parallel()
			ctx := t.Context()
			db := testdb.Postgres(t)
			app := cli{dir: t.TempDir(), env: map[string]string{
				"DATABASE_URL": db.Config().ConnString(), "GRAIL_ENV": "test", "GRAIL_SQLITE_PATH": "",
			}}
			check := func(err error) {
				t.Helper()
				if err != nil {
					t.Fatal(err)
				}
			}
			run := func(args ...string) {
				t.Helper()
				check(app.run(ctx, args))
			}
			dir := app.path("db/migrate")
			first := filepath.Join(dir, "001_create_jobs.job.sql")
			var local string
			const q job.Queue[string] = "welcome"
			if path == "upgrade" {
				original, err := fs.ReadFile(job.Migrations(), "001_create_jobs.sql")
				check(err)
				local = "-- local customization\n" + string(original)
				check(os.MkdirAll(dir, 0755))
				check(os.WriteFile(first, []byte(local), 0644))
				run("db:migrate")
				// Migration 1 predates priority and the current Go enqueue statement.
				_, err = db.Exec(ctx, `INSERT INTO grail_jobs.pending(queue,payload) VALUES ('welcome','"first"')`)
				check(err)
				run("g", "install", "job")
				checkLockedUpgrade(t, db, app, check)
			}
			run("g", "install", "job")
			run("db:migrate")
			if path == "fresh" {
				check(pgx.BeginFunc(ctx, db, func(tx pgx.Tx) error { return q.Enqueue(ctx, tx, "first") }))
			}
			run("g", "install", "job")
			run("db:migrate")
			run("db:check")
			// db:check allows applied versions with missing files. Require a
			// one-to-one match with the complete package after reinstall.
			scripts, err := fs.Glob(job.Migrations(), "*.sql")
			check(err)
			r := migrate.Runner{URL: app.env["DATABASE_URL"], Environment: "test", Sources: []fs.FS{os.DirFS(dir)}}
			files, err := r.Status(ctx)
			check(err)
			if len(files) != len(scripts) {
				t.Fatalf("got %d migration versions, want %d", len(files), len(scripts))
			}
			for i, file := range files {
				_, name, _ := strings.Cut(scripts[i], "_")
				if !file.Applied || file.Scope != "job" || file.Name+".sql" != name {
					t.Fatalf("unexpected migration after reinstall: %+v", file)
				}
			}
			if path == "upgrade" {
				got, err := os.ReadFile(first)
				check(err)
				if string(got) != local {
					t.Fatal("reinstall overwrote the application's migration")
				}
			}
			check(pgx.BeginFunc(ctx, db, func(tx pgx.Tx) error { return q.Enqueue(ctx, tx, "second") }))
			for _, want := range []string{"first", "second", ""} {
				calls := 0
				worked, err := q.WorkOneTx(ctx, db, func(_ context.Context, _ pgx.Tx, _ int64, body string) error {
					calls++
					if body != want {
						t.Errorf("got %q, want %q", body, want)
					}
					return nil
				})
				if err != nil || worked != (want != "") || calls > 1 || (calls == 1) != worked {
					t.Fatalf("want %q, worked %v, calls %d: %v", want, worked, calls, err)
				}
			}
		})
	}
}

func checkLockedUpgrade(t *testing.T, db *pgxpool.Pool, app cli, check func(error)) {
	t.Helper()
	ctx := t.Context()
	tx, err := db.Begin(ctx)
	check(err)
	defer tx.Rollback(context.Background())
	_, err = tx.Exec(ctx, "SELECT id FROM grail_jobs.pending FOR UPDATE")
	check(err)
	u, err := url.Parse(app.env["DATABASE_URL"])
	check(err)
	opts := u.Query()
	opts.Set("lock_timeout", "100ms")
	u.RawQuery = opts.Encode()
	locked := cli{dir: app.dir, env: maps.Clone(app.env)}
	locked.env["DATABASE_URL"] = u.String()
	var pg *pgconn.PgError
	if err := locked.run(ctx, []string{"db:migrate"}); !errors.As(err, &pg) || pg.Code != "55P03" {
		t.Fatalf("expected migration lock timeout, got %v", err)
	}
	check(tx.Rollback(ctx))
	var versions []string
	err = db.QueryRow(ctx, "SELECT array_agg(version) FROM public.schema_migrations").Scan(&versions)
	check(err)
	if len(versions) != 1 || versions[0] != "1" {
		t.Fatalf("unexpected migration state after timeout: %v", versions)
	}
}
