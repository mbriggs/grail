// Package testapp prepares private databases for Campfire tests.
package testapp

import (
	"database/sql"
	"testing"

	"github.com/mbriggs/grail/examples/campfire/db"
	"github.com/mbriggs/grail/testdb"
	_ "modernc.org/sqlite"
)

var copyDatabase = testdb.LazySQLiteTemplate(database.Migrations)

// Database gives each test a private copy of the migrated SQLite database.
func Database(t testing.TB) *sql.DB {
	t.Helper()
	return copyDatabase(t)
}
