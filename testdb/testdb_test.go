package testdb_test

import (
	"database/sql"
	"errors"
	"net/url"
	"os"
	"testing"
	"testing/fstest"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/mbriggs/grail/testdb"
	_ "modernc.org/sqlite"
)

var migrations = fstest.MapFS{
	"001_items.sql":  {Data: []byte("CREATE TABLE items(id INTEGER PRIMARY KEY)")},
	"002_orders.sql": {Data: []byte("CREATE TABLE orders(item INTEGER REFERENCES items(id))")},
}

const state = "SELECT value, (SELECT count(*) FROM items) FROM grail_metadata WHERE key='environment'"

func TestSQLite(t *testing.T) {
	var path string
	t.Run("commit", func(t *testing.T) {
		ctx := t.Context()
		a := testdb.SQLite(t, migrations)
		if err := a.QueryRowContext(ctx, "SELECT file FROM pragma_database_list WHERE name='main'").Scan(&path); err != nil {
			t.Fatal(err)
		}
		if _, err := a.ExecContext(ctx, "INSERT INTO items VALUES (1)"); err != nil {
			t.Fatal(err)
		}
		a.SetMaxIdleConns(0)
		if _, err := a.ExecContext(ctx, "INSERT INTO orders VALUES (2)"); err == nil {
			t.Fatal("foreign keys disabled")
		}
		b := testdb.SQLite(t, migrations)
		for i, db := range []*sql.DB{b, a} {
			var env string
			var count int
			if err := db.QueryRowContext(ctx, state).Scan(&env, &count); err != nil || env != "test" || count != i {
				t.Fatal(env, count, err)
			}
		}
	})
	if path == "" {
		t.Fatal("missing private file")
	}
	if _, err := os.Stat(path); !errors.Is(err, os.ErrNotExist) {
		t.Fatal("file survived cleanup", err)
	}
}

func TestEmptySQLite(t *testing.T) {
	db := testdb.SQLite(t)
	var path string
	if err := db.QueryRowContext(t.Context(), "SELECT file FROM pragma_database_list WHERE name='main'").Scan(&path); err != nil {
		t.Fatal(err)
	}
	db.SetMaxIdleConns(0)
	if err := os.Remove(path); err != nil {
		t.Fatal(err)
	}
	if db.PingContext(t.Context()) == nil {
		t.Fatal("silently recreated a missing test database")
	}
}

func TestPostgres(t *testing.T) {
	raw := os.Getenv("GRAIL_TEST_URL")
	if raw == "" {
		t.Skip("set GRAIL_TEST_URL for PostgreSQL integration tests")
	}
	ctx := t.Context()
	admin, err := pgx.Connect(ctx, raw)
	if err != nil {
		t.Fatal(err)
	}
	defer admin.Close(ctx)
	u, err := url.Parse(raw)
	if err != nil {
		t.Fatal(err)
	}
	query := u.Query()
	query.Set("dbname", admin.Config().Database)
	u.RawQuery = query.Encode()
	var names []string
	t.Run("commit", func(t *testing.T) {
		a := testdb.Postgres(t, u.String(), migrations)
		if _, err := a.Exec(ctx, "INSERT INTO items VALUES (1)"); err != nil {
			t.Fatal(err)
		}
		b := testdb.Postgres(t, u.String(), migrations)
		for i, db := range []*pgxpool.Pool{b, a} {
			var name, env string
			var count int
			if err := db.QueryRow(ctx, "SELECT current_database(), value, (SELECT count(*) FROM items) FROM grail_metadata WHERE key='environment'").Scan(&name, &env, &count); err != nil || env != "test" || count != i || name == admin.Config().Database {
				t.Fatal(name, env, count, err)
			}
			names = append(names, name)
		}
	})
	var left int
	if err := admin.QueryRow(ctx, "SELECT count(*) FROM pg_database WHERE datname=ANY($1)", names).Scan(&left); err != nil || left != 0 || len(names) != 2 {
		t.Fatal(names, left, err)
	}
}
