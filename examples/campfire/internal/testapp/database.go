// Package testapp prepares private databases for Campfire tests.
package testapp

import (
	"database/sql"
	"testing"

	"github.com/mbriggs/grail/examples/campfire/db"
	"github.com/mbriggs/grail/testdb"
	_ "modernc.org/sqlite"
)

// Database migrates a temporary SQLite file and cleans it up after the test.
func Database(t testing.TB) *sql.DB {
	t.Helper()
	return testdb.SQLite(t, database.Migrations)
}
