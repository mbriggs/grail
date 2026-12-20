package testdb_test

import (
	"database/sql"
	"errors"
	"net/url"
	"os"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"testing/fstest"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/mbriggs/grail/internal/testcases"
	"github.com/mbriggs/grail/record/sqlite"
	"github.com/mbriggs/grail/testdb"
	modernc "modernc.org/sqlite"
	sqlite3 "modernc.org/sqlite/lib"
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
		path = testdb.SQLitePath(t, a)
		if _, err := a.ExecContext(ctx, "INSERT INTO items VALUES (1)"); err != nil {
			t.Fatal(err)
		}
		a.SetMaxIdleConns(0)
		if _, err := a.ExecContext(ctx, "INSERT INTO orders VALUES (2)"); err == nil {
			t.Fatal("foreign keys disabled")
		}
		b := testdb.SQLite(t, migrations)
		other := testdb.SQLitePath(t, b)
		if path == other {
			t.Fatal("private databases share a file")
		}
		if _, err := b.ExecContext(ctx, "ATTACH DATABASE ? AS catalog", path); err != nil {
			t.Fatal(err)
		}
		if got := testdb.SQLitePath(t, b); got != other {
			t.Fatalf("main database after attach: got %q, want %q", got, other)
		}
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
	path := testdb.SQLitePath(t, db)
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

func TestPostgresTx(t *testing.T) {
	raw := os.Getenv("GRAIL_TEST_URL")
	if raw == "" {
		t.Skip("set GRAIL_TEST_URL for PostgreSQL integration tests")
	}
	db := testdb.Postgres(t, raw, migrations)
	for _, end := range []string{"open", "aborted", "rolled back"} {
		var tx pgx.Tx
		t.Run(end, func(t *testing.T) {
			tx = testdb.PostgresTx(t, db.Config().ConnString())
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

func TestSQLiteQueries(t *testing.T) {
	t.Run("statements", checkSQLiteStatements)
	ctx := t.Context()
	setup := testdb.SQLite(t, migrations)
	db, take := testdb.SQLiteQueries(t, setup)
	check := func(want int64) {
		t.Helper()
		if n := take(); n != want {
			t.Fatalf("got %d driver calls, want %d", n, want)
		}
	}
	if _, err := setup.ExecContext(t.Context(), "INSERT INTO items VALUES(1)"); err != nil {
		t.Fatal(err)
	}
	put, err := db.PrepareContext(ctx, "INSERT INTO orders VALUES(?)")
	if err != nil {
		t.Fatal(err)
	}
	defer func() {
		if closeErr := put.Close(); closeErr != nil {
			t.Error(closeErr)
		}
	}()
	get, err := db.PrepareContext(t.Context(), "SELECT count(*) FROM orders")
	if err != nil {
		t.Fatal(err)
	}
	defer func() {
		if closeErr := get.Close(); closeErr != nil {
			t.Error(closeErr)
		}
	}()
	check(0)
	for _, id := range []int{1, 2, 1} {
		if _, err := put.ExecContext(ctx, id); (err != nil) != (id == 2) {
			t.Fatalf("item %d: %v", id, err)
		}
	}
	var n int
	if err := get.QueryRowContext(t.Context()).Scan(&n); err != nil || n != 2 {
		t.Fatal(n, err)
	}
	check(4)
	for _, commit := range []bool{true, false} {
		tx, err := db.BeginTx(ctx, nil)
		if err != nil {
			t.Fatal(err)
		}
		check(1)
		if _, execErr := tx.ExecContext(ctx, "INSERT INTO orders VALUES(1)"); execErr != nil {
			testcases.Rollback(t, tx)
			t.Fatal(execErr)
		}
		if commit {
			err = tx.Commit()
		} else {
			err = tx.Rollback()
		}
		if err != nil {
			t.Fatal(err)
		}
		check(2)
	}
	if err := setup.QueryRowContext(t.Context(), "SELECT count(*) FROM orders").Scan(&n); err != nil || n != 3 {
		t.Fatal(n, err)
	}
	check(0)
	db.SetMaxOpenConns(4)
	var group sync.WaitGroup
	for range 32 {
		group.Go(func() {
			var id int
			if err := db.QueryRowContext(ctx, "SELECT id FROM items").Scan(&id); err != nil || id != 1 {
				t.Error(id, err)
			}
		})
	}
	group.Wait()
	check(32)
	check(0)
}

func checkSQLiteStatements(t *testing.T) {
	db, take := testdb.SQLiteStatements(t, testdb.SQLite(t, migrations))
	ctx := t.Context()
	const insert = "INSERT INTO items VALUES(?)"
	put, err := db.PrepareContext(ctx, insert)
	if err != nil {
		t.Fatal(err)
	}
	defer func() {
		if closeErr := put.Close(); closeErr != nil {
			t.Error(closeErr)
		}
	}()
	if got := take(); len(got) != 0 {
		t.Fatalf("preparation logged %q", got)
	}
	if _, err = put.ExecContext(ctx, 23); err != nil {
		t.Fatal(err)
	}
	if _, err = put.ExecContext(ctx, 23); err == nil {
		t.Fatal("duplicate insert succeeded")
	}
	first := take()
	tx, err := db.BeginTx(ctx, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer testcases.Rollback(t, tx)
	const lookup = "SELECT id FROM items WHERE id=?"
	var id int
	if err = tx.QueryRowContext(ctx, lookup, 23).Scan(&id); err != nil || id != 23 {
		t.Fatal(id, err)
	}
	if err = tx.Rollback(); err != nil {
		t.Fatal(err)
	}
	if got := take(); !slices.Equal(got, []string{"BEGIN", lookup, "ROLLBACK"}) {
		t.Fatalf("transaction statements %q", got)
	}
	if !slices.Equal(first, []string{insert, insert}) || len(take()) != 0 {
		t.Fatalf("prepared statement log changed across reads: %q", first)
	}
}

func TestSQLiteQueryLimit(t *testing.T) {
	setup := testdb.SQLite(t)
	db, take := testdb.SQLiteQueries(t, setup)
	if db.Driver() != setup.Driver() {
		t.Fatal("measured pool changed drivers")
	}
	ctx := t.Context()
	conn, err := db.Conn(ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer testcases.Close(t, conn)
	// Keep the native limit effective through the counting wrapper.
	if _, err := modernc.Limit(conn, sqlite3.SQLITE_LIMIT_VARIABLE_NUMBER, 1); err != nil {
		t.Fatal(err)
	}
	var sum int
	if err := conn.QueryRowContext(ctx, "SELECT ? + ?", 1, 2).Scan(&sum); err == nil {
		t.Fatal("accepted two parameters")
	}
	if err := conn.QueryRowContext(ctx, "SELECT sum(value) FROM json_each(?)", sqlite.JSON([]int{1, 2})).Scan(&sum); err != nil || sum != 3 {
		t.Fatal(sum, err)
	}
	if n := take(); n != 2 {
		t.Fatalf("got %d calls, want one rejected and one successful query", n)
	}
}

func TestSQLitePlan(t *testing.T) {
	db := testdb.SQLite(t, migrations)
	tx, err := db.BeginTx(t.Context(), nil)
	if err != nil {
		t.Fatal(err)
	}
	defer testcases.Rollback(t, tx)
	plan := testdb.SQLitePlan(t, tx, "DELETE FROM items WHERE id=? OR id>?", 1, 4)
	if !strings.Contains(plan, "MULTI-INDEX OR") || strings.Count(plan, "SEARCH items USING INTEGER PRIMARY KEY") != 2 {
		t.Fatal(plan)
	}
}

func TestSQLiteFixture(t *testing.T) {
	t.Run("unseeded", checkSQLiteTemplate)
	t.Run("failed setup", checkSQLiteRetry)
	var calls atomic.Int32
	fixture := testdb.SQLiteFixture(func(t testing.TB, db *sql.DB) int {
		calls.Add(1)
		if _, err := db.ExecContext(t.Context(), "INSERT INTO items VALUES (41)"); err != nil {
			t.Fatal(err)
		}
		wal, err := os.Stat(testdb.SQLitePath(t, db) + "-wal")
		if err != nil || wal.Size() <= 32 {
			t.Fatalf("expected a WAL frame before copying, file %v, error %v", wal, err)
		}
		return 41
	}, migrations)

	check := func(t *testing.T) {
		db, id := fixture(t)
		if id != 41 {
			t.Fatal(id)
		}
		if _, err := db.ExecContext(t.Context(), "INSERT INTO orders VALUES (42)"); err == nil {
			t.Fatal("foreign keys disabled")
		}
		if _, err := db.ExecContext(t.Context(), "INSERT INTO orders VALUES (?)", id); err != nil {
			t.Fatal(err)
		}
		if _, err := db.ExecContext(t.Context(), "INSERT INTO items VALUES (42)"); err != nil {
			t.Fatal(err)
		}
	}
	t.Run("concurrent", func(t *testing.T) {
		for range 6 {
			t.Run("copy", func(t *testing.T) {
				t.Parallel()
				check(t)
			})
		}
	})
	// The test that built the fixture and its temporary directory are gone.
	t.Run("later", check)
	if calls.Load() != 1 {
		t.Fatal("seed calls", calls.Load())
	}
}

func checkSQLiteTemplate(t *testing.T) {
	files := fstest.MapFS{"001_items.sql": migrations["001_items.sql"]}
	open := testdb.SQLiteTemplate(files)
	// A template takes its snapshot on first use, even when declared at init.
	files["002_orders.sql"] = migrations["002_orders.sql"]
	var path string
	t.Run("writer", func(t *testing.T) {
		db := open(t)
		path = testdb.SQLitePath(t, db)
		if _, err := db.ExecContext(t.Context(), "INSERT INTO items VALUES (1)"); err != nil {
			t.Fatal(err)
		}
		if _, err := db.ExecContext(t.Context(), "INSERT INTO orders VALUES (1)"); err != nil {
			t.Fatal(err)
		}
	})
	if _, err := os.Stat(path); !errors.Is(err, os.ErrNotExist) {
		t.Fatal("copy survived test cleanup", err)
	}
	files["003_stock.sql"] = &fstest.MapFile{Data: []byte("ALTER TABLE items ADD COLUMN stock INTEGER")}
	check := func(t *testing.T, db *sql.DB, columns int) {
		t.Helper()
		var items, fields int
		err := db.QueryRowContext(t.Context(),
			"SELECT (SELECT count(*) FROM items), count(*) FROM pragma_table_info('items')").Scan(&items, &fields)
		if err != nil || items != 0 || fields != columns {
			t.Fatalf("got %d items and %d columns, want 0 and %d, error %v", items, fields, columns, err)
		}
		if _, err := db.ExecContext(t.Context(), "INSERT INTO orders VALUES (1)"); err == nil {
			t.Fatal("copy accepted an order without an item")
		}
	}
	check(t, open(t), 1)
	check(t, testdb.SQLiteTemplate(files)(t), 2)
	check(t, testdb.SQLite(t, files), 2)
}

func checkSQLiteRetry(t *testing.T) {
	var failed *sql.DB
	var path string
	const stop = "seed interrupted"
	open := testdb.SQLiteFixture(func(t testing.TB, db *sql.DB) int {
		if failed == nil {
			failed, path = db, testdb.SQLitePath(t, db)
			panic(stop)
		}
		return 42
	}, migrations)
	t.Run("first use", func(t *testing.T) {
		defer func() {
			if got := recover(); got != stop {
				t.Fatalf("expected interrupted seed, got %v", got)
			}
		}()
		open(t)
	})
	if err := failed.PingContext(t.Context()); err == nil {
		t.Fatal("interrupted seed left a pool open")
	}
	if _, err := os.Stat(path); !errors.Is(err, os.ErrNotExist) {
		t.Fatal("interrupted seed left a file", err)
	}
	db, value := open(t)
	if err := db.PingContext(t.Context()); err != nil || value != 42 {
		t.Fatalf("retry returned %d, error %v", value, err)
	}
}

func TestPostgresFixture(t *testing.T) {
	raw := os.Getenv("GRAIL_TEST_URL")
	if raw == "" {
		t.Skip("set GRAIL_TEST_URL for PostgreSQL integration tests")
	}
	seeds := 0
	fixture := testdb.PostgresFixture(t, raw, func(t testing.TB, db *pgxpool.Pool) int {
		seeds++
		if _, err := db.Exec(t.Context(), "INSERT INTO items VALUES (42)"); err != nil {
			t.Fatal(err)
		}
		return 42
	}, migrations)
	for range 2 {
		db, id := fixture(t)
		counted, check := testdb.PostgresQueries(t, db)
		plan := testdb.PostgresPlan(t, db, "DELETE FROM items WHERE id=$1", id)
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
	}
	if seeds != 1 {
		t.Fatal(seeds)
	}
}
