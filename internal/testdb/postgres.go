// Package testdb provisions isolated databases for PostgreSQL integration tests.
package testdb

import (
	"context"
	"crypto/rand"

	"io/fs"
	"net/url"
	"os"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
	"grail/migrate"
)

// Postgres creates a private database and drops it after the pool closes.
func Postgres(t testing.TB, sources ...fs.FS) *pgxpool.Pool {
	t.Helper()
	raw := os.Getenv("GRAIL_TEST_URL")
	if raw == "" {
		t.Skip("set GRAIL_TEST_URL for PostgreSQL integration tests")
	}
	u, err := url.Parse(raw)
	if err != nil || (u.Scheme != "postgres" && u.Scheme != "postgresql") {
		t.Fatal("GRAIL_TEST_URL must be a PostgreSQL URL")
	}
	ctx := t.Context()
	admin, err := pgx.Connect(ctx, raw)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { admin.Close(context.Background()) })
	name := "grail_test_" + rand.Text()
	ident := pgx.Identifier{name}.Sanitize()
	if _, err := admin.Exec(ctx, "CREATE DATABASE "+ident); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
		defer cancel()
		if _, err := admin.Exec(ctx, "DROP DATABASE "+ident+" WITH (FORCE)"); err != nil {
			t.Error(err)
		}
	})
	u.Path = "/" + name
	u.RawPath = ""
	params := u.Query()
	params.Del("dbname")
	params.Del("database")
	u.RawQuery = params.Encode()
	config, err := pgxpool.ParseConfig(u.String())
	if err != nil {
		t.Fatal(err)
	}
	if config.ConnConfig.Database != name {
		t.Fatalf("unexpected target database %q", config.ConnConfig.Database)
	}
	if len(sources) > 0 {
		runner := migrate.Runner{URL: u.String(), Environment: "test", Sources: sources}
		if err := runner.Migrate(ctx); err != nil {
			t.Fatal(err)
		}
	}
	pool, err := pgxpool.NewWithConfig(ctx, config)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(pool.Close)
	return pool
}
