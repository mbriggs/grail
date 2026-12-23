package main

import (
	"errors"
	"os"
	"strings"
	"testing"

	"github.com/mbriggs/grail/internal/sqlitefile"
	"github.com/mbriggs/grail/internal/testcases"
	"github.com/mbriggs/grail/internal/testdb"
	"github.com/mbriggs/grail/migrate"
)

func TestSeed(t *testing.T) {
	t.Parallel()
	for _, engine := range []string{"postgres", "sqlite"} {
		t.Run(engine, func(t *testing.T) {
			t.Parallel()
			ctx := t.Context()
			app := cli{dir: t.TempDir(), env: map[string]string{"GRAIL_ENV": "production", "GRAIL_SQLITE_PATH": ""}}
			must := func(err error) {
				t.Helper()
				if err != nil {
					t.Fatal(err)
				}
			}
			var count func(*int) error
			var lock func() func()
			const query = "SELECT count(*) FROM seeds"
			if engine == "postgres" {
				pool := testdb.Postgres(t)
				app.env["DATABASE_URL"] = pool.Config().ConnString()
				count = func(n *int) error { return pool.QueryRow(ctx, query).Scan(n) }
				lock = func() func() {
					tx, err := pool.Begin(ctx)
					must(err)
					_, err = tx.Exec(ctx, "SELECT pg_advisory_xact_lock(715230441995)")
					must(err)
					return func() { must(tx.Rollback(ctx)) }
				}
			} else {
				path := app.path("shop.sqlite")
				app.env["GRAIL_SQLITE_PATH"] = path
				db, err := sqlitefile.Open(path, false)
				must(err)
				defer testcases.Close(t, db)
				count = func(n *int) error { return db.QueryRowContext(ctx, query).Scan(n) }
				lock = func() func() {
					tx, err := db.BeginTx(ctx, nil)
					must(err)
					_, err = tx.ExecContext(ctx, "DELETE FROM seeds WHERE 0")
					must(err)
					return func() { must(tx.Rollback()) }
				}
			}
			must(os.MkdirAll(app.path("db/migrate"), 0700))
			write := func(path, body string) { t.Helper(); must(os.WriteFile(app.path(path), []byte(body), 0600)) }
			write("db/migrate/001_create.sql", "CREATE TABLE seeds(id integer)")
			must(app.run(ctx, []string{"db:migrate"}))
			seed := func(body string) error {
				write("db/seeds.sql", body)
				return app.run(ctx, []string{"db:seed"})
			}
			for _, body := range []string{"", "-- no rows\n/* yet */"} {
				if err := seed(body); err != nil {
					t.Errorf("empty seed %q: %v", body, err)
				}
			}
			const insert = "INSERT INTO seeds VALUES(1)"
			app.env["GRAIL_ENV"] = "development"
			if err := seed(insert); err == nil || !strings.Contains(err.Error(), "environment") {
				t.Errorf("wrong environment: %v", err)
			}
			app.env["GRAIL_ENV"] = "production"
			unlock := lock()
			if err := seed(insert); !errors.Is(err, migrate.ErrLocked) {
				t.Errorf("held lock: %v", err)
			}
			unlock()
			if err := seed(insert + "; INSERT INTO missing VALUES(2)"); err == nil {
				t.Error("accepted failed seed")
			}
			write("db/migrate/002_pending.sql", "SELECT 1")
			if err := seed(insert); !errors.Is(err, migrate.ErrPending) {
				t.Errorf("pending: %v", err)
			}
			must(os.Mkdir(app.path("extra"), 0700))
			write("extra/003_pending.sql", "SELECT 1")
			if err := app.run(ctx, []string{"db:seed", "--path", "extra"}); !errors.Is(err, migrate.ErrPending) {
				t.Errorf("pending custom migration: %v", err)
			}
			var n int
			must(count(&n))
			if n != 0 {
				t.Errorf("%d writes from rejected seeds", n)
			}
			must(app.run(ctx, []string{"db:migrate"}))
			must(seed(insert))
			must(count(&n))
			if n != 1 {
				t.Errorf("after retry: %d rows", n)
			}
		})
	}
}
