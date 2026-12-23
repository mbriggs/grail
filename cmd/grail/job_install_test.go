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

	"github.com/jackc/pgx/v5/pgconn"
	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/mbriggs/grail/cable"
	"github.com/mbriggs/grail/cache"
	"github.com/mbriggs/grail/internal/testcases"
	"github.com/mbriggs/grail/internal/testdb"
	"github.com/mbriggs/grail/job"
	"github.com/mbriggs/grail/mailbox"
	"github.com/mbriggs/grail/mailer/deliveries"
	"github.com/mbriggs/grail/migrate"
	migratepg "github.com/mbriggs/grail/migrate/pg"
	"github.com/mbriggs/grail/record"
	"github.com/mbriggs/grail/record/pg"
)

func postgresInstaller(t *testing.T, db *pgxpool.Pool) (cli, func(...string)) {
	t.Helper()
	app := cli{dir: t.TempDir(), env: map[string]string{
		"DATABASE_URL": db.Config().ConnString(), "GRAIL_ENV": "test", "GRAIL_SQLITE_PATH": "",
	}}
	return app, func(args ...string) {
		t.Helper()
		if err := app.run(t.Context(), args); err != nil {
			t.Fatal(args, err)
		}
	}
}

// Start with a genuinely fresh database in both cases. Rolling back the
// current schema would let a leftover function mask an install dependency.
func TestQueueInstall(t *testing.T) {
	t.Parallel()
	for _, path := range []string{"fresh", "upgrade"} {
		t.Run(path, func(t *testing.T) {
			t.Parallel()
			ctx := t.Context()
			db := testdb.Postgres(t)
			app, run := postgresInstaller(t, db)
			check := func(err error) {
				t.Helper()
				if err != nil {
					t.Fatal(err)
				}
			}
			dir := app.path("db/migrate")
			scripts, err := fs.Glob(job.Migrations(), "*.sql")
			check(err)
			capture, err := fs.Glob(deliveries.Migrations(), "*.sql")
			check(err)
			scripts = append(scripts, capture...)
			run("g", "install", "job")
			migrations, err := os.OpenRoot(dir)
			check(err)
			defer testcases.Close(t, migrations)
			const q job.Queue[string] = "welcome"
			records := pg.Open(db)
			var first, local string
			if path == "upgrade" {
				files, readDirErr := fs.ReadDir(migrations.FS(), ".")
				check(readDirErr)
				if len(files) == 0 {
					t.Fatal("job install produced no migrations")
				}
				first = files[0].Name()
				original, readErr := migrations.ReadFile(first)
				check(readErr)
				local = "-- local customization\n" + string(original)
				check(migrations.WriteFile(first, []byte(local), 0600))
			}
			run("db:migrate")
			check(records.Transaction(ctx, func(tx record.Tx) error { return q.Enqueue(ctx, tx, "first") }))
			if path == "upgrade" {
				// Exercise a future additive migration with a job already queued.
				const next = "999_add_dispatch_note.sql"
				upgrade := fstest.MapFS{next: {Data: []byte(`ALTER TABLE grail_jobs.pending ADD COLUMN dispatch_note text;
---- create above / drop below ----
ALTER TABLE grail_jobs.pending DROP COLUMN dispatch_note;`)}}
				_, copyErr := migrate.Copy(dir, "job", upgrade)
				check(copyErr)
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
			r := migrate.Runner{Connect: migratepg.Connect, URL: app.env["DATABASE_URL"], Environment: "test", Sources: []fs.FS{migrations.FS()}}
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
				got, readErr := migrations.ReadFile(first)
				check(readErr)
				if string(got) != local {
					t.Fatal("reinstall overwrote the application's migration")
				}
			}
			check(records.Transaction(ctx, func(tx record.Tx) error { return q.Enqueue(ctx, tx, "second") }))
			for _, want := range []string{"first", "second", ""} {
				calls := 0
				poll, pollErr := q.HandleTx(func(_ context.Context, _ record.Tx, _ int64, body string) error {
					calls++
					if body != want {
						t.Errorf("got %q, want %q", body, want)
					}
					return nil
				}).Poll(records)
				if pollErr != nil {
					t.Fatal(pollErr)
				}
				worked, err := poll(ctx)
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
	defer testdb.Rollback(t, tx)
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
	pool := testdb.Postgres(t)
	db := pg.Open(pool)
	app, run := postgresInstaller(t, pool)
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
	if worked, err := (mailbox.Router{}).ProcessOne(ctx, db, func(context.Context, record.Tx, *mail.Message) error { return nil }); err != nil || !worked {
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

// A shop with jobs and inbound mail adds caching and broadcasts after
// copying the counters migration directly. Existing counters must survive.
func TestStorePackageReinstall(t *testing.T) {
	t.Parallel()
	ctx := t.Context()
	db := testdb.Postgres(t)
	app, run := postgresInstaller(t, db)
	dir := app.path("db/migrate")
	if err := os.CopyFS(dir, os.DirFS("../../examples/store/db/migrate")); err != nil {
		t.Fatal(err)
	}
	sql, err := fs.ReadFile(cache.Migrations(), "001_create_counters.sql")
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "20261201000130_create_counters.sql"), sql, 0600); err != nil {
		t.Fatal(err)
	}
	run("db:migrate")
	store := cache.Store{DB: pg.Wrap(db)}
	checkCount := func(want int64) {
		t.Helper()
		if got, err := store.Increment(ctx, "orders", time.Hour); err != nil || got != want {
			t.Fatalf("orders = %d, want %d, err %v", got, want, err)
		}
	}
	checkCount(1)
	run("g", "install", "cache", "cable")
	run("db:migrate")
	if err := store.Set(ctx, "latest", []byte("order"), time.Hour); err != nil {
		t.Fatal(err)
	}
	events := cable.Log{DB: pg.Wrap(db)}
	if pos, err := events.Broadcast(ctx, "orders", []byte("created")); err != nil || pos != 1 {
		t.Fatal(pos, err)
	}
	before := migrationContents(t, dir)
	run("g", "install", "cable", "job", "cache", "mailbox")
	if !maps.Equal(before, migrationContents(t, dir)) {
		t.Fatal("reinstall changed the shop migration history")
	}
	run("db:check")
	run("db:migrate")
	checkCount(2)
	if got, ok, err := store.Get(ctx, "latest"); err != nil || !ok || string(got) != "order" {
		t.Fatal(got, ok, err)
	}
	if rows, err := events.Read(ctx, "orders", 0, 1); err != nil || len(rows) != 1 || string(rows[0].Payload) != "created" {
		t.Fatal(rows, err)
	}
}
