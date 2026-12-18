// Package testdb provisions a private database per test for application
// workflows that need committed data. Stop workers before test cleanup.
package testdb

import (
	"database/sql"
	"io/fs"
	"os"
	"path/filepath"
	"testing"

	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/mbriggs/grail/internal/testdb"
	"github.com/mbriggs/grail/migrate"
	"github.com/mbriggs/grail/record/sqlite"
)

// Postgres creates a random database on the server at adminURL, migrates
// it for the test environment and drops it at cleanup. Use a direct
// PostgreSQL URL for a test role with CREATEDB on a dedicated test server.
func Postgres(t testing.TB, adminURL string, sources ...fs.FS) *pgxpool.Pool {
	t.Helper()
	return testdb.Fresh(t, adminURL, sources...)
}

// SQLite migrates a temporary file and opens it with the generated
// application's connection settings. Register the "sqlite" driver in
// the test program. Cleanup closes the pool and removes the directory.
func SQLite(t testing.TB, sources ...fs.FS) *sql.DB {
	t.Helper()
	file, err := os.CreateTemp(t.TempDir(), "test-*.sqlite3")
	if err != nil {
		t.Fatal(err)
	}
	if err := file.Close(); err != nil {
		t.Fatal(err)
	}
	path, err := filepath.Abs(file.Name())
	if err != nil {
		t.Fatal(err)
	}
	runner := migrate.Runner{SQLitePath: path, Environment: "test", Sources: sources}
	if err := runner.Migrate(t.Context()); err != nil {
		t.Fatal(err)
	}
	db, err := sqlite.Open(t.Context(), path)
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
