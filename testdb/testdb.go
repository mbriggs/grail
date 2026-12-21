// Package testdb isolates SQLite tests with private databases and transactions.
// Use github.com/mbriggs/grail/testdb/pg for PostgreSQL tests.
package testdb

import (
	"database/sql"
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"sync"
	"testing"

	"github.com/mbriggs/grail/migrate"
	"github.com/mbriggs/grail/record/sqlite"
)

// SQLite migrates a temporary file and opens it with the generated
// application's connection settings. Register the "sqlite" driver in
// the test program. Cleanup closes the pool and removes the directory.
func SQLite(t testing.TB, sources ...fs.FS) *sql.DB {
	t.Helper()
	return migrateSQLite(t, sqliteFile(t), sources)
}

func migrateSQLite(t testing.TB, path string, sources []fs.FS) *sql.DB {
	t.Helper()
	runner := migrate.Runner{SQLitePath: path, Environment: "test", Sources: sources}
	if err := runner.Migrate(t.Context()); err != nil {
		t.Fatal(err)
	}
	return openSQLite(t, path)
}

// SQLiteTemplate migrates once on first use and opens a private copy per
// call. Keep the returned function for tests that share a small, stable
// schema. It retains the migrated database in memory. Use SQLite instead
// when migrations must run for every test.
func SQLiteTemplate(sources ...fs.FS) func(testing.TB) *sql.DB {
	return sqliteCopies(nil, sources)
}

// SQLiteFixture returns a test helper that migrates and seeds once, then
// opens a private copy per call. Use it for small, stable fixtures. The
// helper keeps the database image in memory and copies T by value, so
// return immutable data such as IDs. Finish all writes and release all
// connections before seed returns. Use SQLite for time-sensitive setup.
func SQLiteFixture[T any](seed func(testing.TB, *sql.DB) T, sources ...fs.FS) func(testing.TB) (*sql.DB, T) {
	var value T
	open := sqliteCopies(func(t testing.TB, db *sql.DB) {
		t.Helper()
		value = seed(t, db)
	}, sources)
	return func(t testing.TB) (*sql.DB, T) {
		t.Helper()
		db := open(t)
		return db, value
	}
}

func sqliteCopies(seed func(testing.TB, *sql.DB), sources []fs.FS) func(testing.TB) *sql.DB {
	var mu sync.Mutex
	var image []byte
	load := func(t testing.TB) []byte {
		t.Helper()
		mu.Lock()
		defer mu.Unlock()
		if image == nil {
			path := sqliteFile(t)
			db := migrateSQLite(t, path, sources)
			if seed != nil {
				seed(t, db)
			}
			image = sqliteImage(t, db, path)
		}
		return image
	}
	return func(t testing.TB) *sql.DB {
		t.Helper()
		data := load(t)
		path := sqliteFile(t)
		if err := os.WriteFile(path, data, 0600); err != nil {
			t.Fatal(err)
		}
		return openSQLite(t, path)
	}
}

func sqliteImage(t testing.TB, db *sql.DB, path string) []byte {
	t.Helper()
	// A copy of the main file alone must include every committed WAL page.
	var busy, pages, written int
	if err := db.QueryRowContext(t.Context(), "PRAGMA main.wal_checkpoint(TRUNCATE)").Scan(&busy, &pages, &written); err != nil {
		t.Fatal(err)
	}
	if busy != 0 || pages != written {
		t.Fatal("testdb: SQLite fixture checkpoint incomplete")
	}
	if err := db.Close(); err != nil {
		t.Fatal(err)
	}
	dir, err := os.OpenRoot(filepath.Dir(path))
	if err != nil {
		t.Fatal(err)
	}
	data, err := dir.ReadFile(filepath.Base(path))
	if readErr := errors.Join(err, dir.Close()); readErr != nil {
		t.Fatal(readErr)
	}
	return data
}

func sqliteFile(t testing.TB) string {
	t.Helper()
	file, err := os.CreateTemp(t.TempDir(), "test-*.sqlite3")
	if err != nil {
		t.Fatal(err)
	}
	if closeErr := file.Close(); closeErr != nil {
		t.Fatal(closeErr)
	}
	path, err := filepath.Abs(file.Name())
	if err != nil {
		t.Fatal(err)
	}
	return path
}

func openSQLite(t testing.TB, path string) *sql.DB {
	t.Helper()
	db, err := sqlite.OpenPool(t.Context(), path)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if err := db.Close(); err != nil {
			t.Error(err)
		}
	})
	return db
}

// SQLitePath returns the main database filename for a worker or a second
// connection. Call it while a connection is available. It fails the test
// for an in-memory database, which cannot be reopened by path.
func SQLitePath(t testing.TB, db *sql.DB) string {
	t.Helper()
	var path string
	if err := db.QueryRowContext(t.Context(), "SELECT file FROM pragma_database_list WHERE name='main'").Scan(&path); err != nil {
		t.Fatal(err)
	}
	if path == "" {
		t.Fatal("testdb: SQLitePath needs a file-backed database")
	}
	return path
}

// SQLiteTx starts a transaction on a migrated test database and rolls it
// back during cleanup. Keep the pool open for the lifetime of the test.
func SQLiteTx(t testing.TB, db *sql.DB) *sql.Tx {
	t.Helper()
	tx, err := db.BeginTx(t.Context(), nil)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if err := tx.Rollback(); err != nil && !errors.Is(err, sql.ErrTxDone) {
			t.Error(err)
		}
	})
	return tx
}
