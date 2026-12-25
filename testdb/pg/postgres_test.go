package pgtest_test

import (
	"errors"
	"net/url"
	"os"
	"strings"
	"testing"
	"testing/fstest"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/mbriggs/grail/internal/testcases"
	"github.com/mbriggs/grail/record/pg"
	"github.com/mbriggs/grail/testdb/pg"
)

var migrations = fstest.MapFS{
	"001_items.sql": {Data: []byte("CREATE TABLE items(id INTEGER PRIMARY KEY)")},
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
	defer testcases.CloseContext(t, admin)
	u, err := url.Parse(raw)
	if err != nil {
		t.Fatal(err)
	}
	query := u.Query()
	query.Set("dbname", admin.Config().Database)
	u.RawQuery = query.Encode()
	var names []string
	t.Run("commit", func(t *testing.T) {
		a := pgtest.Fresh(t, u.String(), migrations)
		if _, err := a.Exec(ctx, "INSERT INTO items VALUES (1)"); err != nil {
			t.Fatal(err)
		}
		b := pgtest.Fresh(t, u.String(), migrations)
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

func TestPostgresTx(t *testing.T) {
	raw := os.Getenv("GRAIL_TEST_URL")
	if raw == "" {
		t.Skip("set GRAIL_TEST_URL for PostgreSQL integration tests")
	}
	db := pgtest.Fresh(t, raw, migrations)
	for _, end := range []string{"open", "aborted", "rolled back"} {
		var tx pgx.Tx
		t.Run(end, func(t *testing.T) {
			tx = pgtest.Tx(t, db.Config().ConnString())
			ctx := t.Context()
			const insert = "INSERT INTO items VALUES (1)"
			if _, err := tx.Exec(ctx, insert); err != nil {
				t.Fatal(err)
			}
			var count int
			if err := db.QueryRow(ctx, "SELECT count(*) FROM items").Scan(&count); err != nil || count != 0 {
				t.Fatal("another connection could see the write", count, err)
			}
			switch end {
			case "aborted":
				if _, err := tx.Exec(ctx, insert); err == nil || tx.Conn().PgConn().TxStatus() != 'E' {
					t.Fatal("expected a failed transaction", err)
				}
			case "rolled back":
				if err := tx.Rollback(ctx); err != nil {
					t.Fatal(err)
				}
			}
		})
		if tx == nil || !tx.Conn().IsClosed() {
			t.Fatal("test connection still open after", end)
		}
		if _, err := tx.Exec(t.Context(), "SELECT 1"); !errors.Is(err, pgx.ErrTxClosed) {
			t.Fatal("test transaction still open after", end, err)
		}
	}
	var count int
	if err := db.QueryRow(t.Context(), "SELECT count(*) FROM items").Scan(&count); err != nil || count != 0 {
		t.Fatal("test writes survived cleanup", count, err)
	}
}

func TestPostgresFixture(t *testing.T) {
	raw := os.Getenv("GRAIL_TEST_URL")
	if raw == "" {
		t.Skip("set GRAIL_TEST_URL for PostgreSQL integration tests")
	}
	open := pgtest.Template(t, raw, migrations)
	clone := open(t)
	for _, single := range []bool{false, true} {
		plan := pgtest.ReadPlan(t, clone, func(db pg.DB) error {
			const q = "SELECT id FROM items WHERE id=$1"
			if single {
				var id int
				return db.QueryRow(t.Context(), q, 1).Scan(&id)
			}
			rows, err := db.Query(t.Context(), q, 1)
			if rows != nil {
				rows.Close()
			}
			return err
		})
		if !strings.Contains(plan, "items") {
			t.Fatal(plan)
		}
	}
	seeds := 0
	fixture := pgtest.Fixture(t, raw, func(t testing.TB, db *pgxpool.Pool) int {
		seeds++
		if _, err := db.Exec(t.Context(), "INSERT INTO items VALUES (42)"); err != nil {
			t.Fatal(err)
		}
		return 42
	}, migrations)
	for range 4 {
		t.Run("clone", func(t *testing.T) {
			t.Parallel()
			db, id := fixture(t)
			counted, check := pgtest.Queries(t, db)
			plan := pgtest.Plan(t, db, "DELETE FROM items WHERE id=$1", id)
			if !strings.Contains(plan, "items") || check(0) != 0 {
				t.Fatal(plan)
			}
			tag, err := counted.Exec(t.Context(), "DELETE FROM items WHERE id=$1", id)
			if err != nil || tag.RowsAffected() != 1 || check(1) != 1 {
				t.Fatal(tag, err)
			}
			var batch pgx.Batch
			batch.Queue("SELECT 1")
			batch.Queue("SELECT 2")
			if err := counted.SendBatch(t.Context(), &batch).Close(); err != nil || check(2) != 2 {
				t.Fatal(err)
			}
		})
	}
	if seeds != 1 {
		t.Fatal(seeds)
	}
}

func TestSessionZone(t *testing.T) {
	raw := os.Getenv("GRAIL_TEST_URL")
	if raw == "" {
		t.Skip("set GRAIL_TEST_URL for PostgreSQL integration tests")
	}
	const setting = "SELECT current_setting('TimeZone')"
	zone := func(row pgx.Row, want string) {
		t.Helper()
		var got string
		if err := row.Scan(&got); err != nil || got != want {
			t.Errorf("session uses %q, want %q: %v", got, want, err)
		}
	}
	db := pgtest.Fresh(t, raw)
	zone(db.QueryRow(t.Context(), setting), "UTC")
	// pg_dump and psql refuse a URL that sets a zone, and applications pass them this one.
	if conn := db.Config().ConnString(); strings.Contains(strings.ToLower(conn), "timezone") {
		t.Error("changed the database's URL", conn)
	}
	zone(pgtest.Template(t, raw)(t).QueryRow(t.Context(), setting), "UTC")
	zone(pgtest.Tx(t, raw).QueryRow(t.Context(), setting), "UTC")
	u, err := url.Parse(raw)
	if err != nil {
		t.Fatal(err)
	}
	query := u.Query()
	query.Set("timezone", "Asia/Tokyo")
	u.RawQuery = query.Encode()
	zone(pgtest.Fresh(t, u.String()).QueryRow(t.Context(), setting), "Asia/Tokyo")
}
