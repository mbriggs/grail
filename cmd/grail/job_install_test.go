package main

import (
	"context"
	"errors"
	"io/fs"
	"maps"
	"net/mail"
	"net/url"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"testing/fstest"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/mbriggs/grail/internal/testdb"
	"github.com/mbriggs/grail/job"
	"github.com/mbriggs/grail/mailbox"
	"github.com/mbriggs/grail/migrate"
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
			scripts, err := fs.Glob(job.Migrations(), "*.sql")
			check(err)
			run("g", "install", "job")
			const q job.Queue[string] = "welcome"
			var first, local string
			if path == "upgrade" {
				files, err := os.ReadDir(dir)
				check(err)
				first = filepath.Join(dir, files[0].Name())
				original, err := os.ReadFile(first)
				check(err)
				local = "-- local customization\n" + string(original)
				check(os.WriteFile(first, []byte(local), 0644))
			}
			run("db:migrate")
			check(pgx.BeginFunc(ctx, db, func(tx pgx.Tx) error { return q.Enqueue(ctx, tx, "first") }))
			if path == "upgrade" {
				// Exercise a future additive migration with a job already queued.
				const next = "999_add_dispatch_note.sql"
				upgrade := fstest.MapFS{next: {Data: []byte(`ALTER TABLE grail_jobs.pending ADD COLUMN dispatch_note text;
---- create above / drop below ----
ALTER TABLE grail_jobs.pending DROP COLUMN dispatch_note;`)}}
				_, err := migrate.Copy(dir, "job", upgrade)
				check(err)
				scripts = append(scripts, next)
				checkLockedUpgrade(t, db, app, check)
				for _, command := range []string{"db:migrate", "db:rollback", "db:migrate"} {
					run(command)
					var installed bool
					check(db.QueryRow(ctx, `SELECT EXISTS(SELECT FROM pg_attribute
                        WHERE attrelid='grail_jobs.pending'::regclass AND attname='dispatch_note' AND NOT attisdropped)`).Scan(&installed))
					if installed != (command == "db:migrate") {
						t.Fatalf("%s: column installed=%v", command, installed)
					}
				}
			}
			run("g", "install", "job")
			run("db:migrate")
			run("db:check")
			// db:check allows applied versions with missing files. Require a
			// one-to-one match with the complete package after reinstall.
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
	versions := func() []string {
		t.Helper()
		var applied []string
		check(db.QueryRow(ctx, "SELECT array_agg(version ORDER BY version) FROM public.schema_migrations").Scan(&applied))
		return applied
	}
	before := versions()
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
	if after := versions(); !slices.Equal(before, after) {
		t.Fatalf("migration state changed after lock timeout: %v -> %v", before, after)
	}
}

func TestMailboxInstall(t *testing.T) {
	t.Parallel()
	ctx := t.Context()
	db := testdb.Postgres(t)
	app := cli{dir: t.TempDir(), env: map[string]string{"DATABASE_URL": db.Config().ConnString(), "GRAIL_ENV": "test", "GRAIL_SQLITE_PATH": ""}}
	run := func(args ...string) {
		t.Helper()
		if err := app.run(ctx, args); err != nil {
			t.Fatal(args, err)
		}
	}
	run("g", "install", "job", "mailbox")
	run("db:migrate")
	raw := []byte("To: shop@example.org\r\n\r\nHi")
	if fresh, err := mailbox.Receive(ctx, db, raw); err != nil || !fresh {
		t.Fatal(fresh, err)
	}
	run("g", "install", "job", "mailbox")
	run("db:check")
	run("db:rollback") // Restore the timestamp-only index with a live receipt.
	if err := app.run(ctx, []string{"db:rollback"}); err == nil || !strings.Contains(err.Error(), "purge inbound mail") {
		t.Fatal(err)
	}
	if worked, err := (mailbox.Router{}).ProcessOne(ctx, db, func(context.Context, pgx.Tx, *mail.Message) error { return nil }); err != nil || !worked {
		t.Fatal(worked, err)
	}
	if n, err := mailbox.Purge(ctx, db, time.Date(9999, 1, 1, 0, 0, 0, 0, time.UTC)); err != nil || n != 1 {
		t.Fatal(n, err)
	}
	run("db:rollback")
	if fresh, err := mailbox.Receive(ctx, db, raw); err == nil || fresh {
		t.Fatal("accepted without mailbox schema")
	}
	run("db:migrate")
	if fresh, err := mailbox.Receive(ctx, db, raw); err != nil || !fresh {
		t.Fatal(fresh, err)
	}
}
