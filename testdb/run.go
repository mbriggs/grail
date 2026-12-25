package testdb

import (
	"testing"

	"github.com/mbriggs/grail/record"
)

// Run executes SQL and ends the test if it fails. Use it to put a database in the state
// that a test starts from. Without arguments, it takes several statements.
func Run(t testing.TB, db record.DB, sql string, args ...any) {
	t.Helper()
	if _, err := db.Exec(t.Context(), sql, args...); err != nil {
		t.Fatalf("%s: %v", sql, err)
	}
}

// Read returns the one value that a query answers, such as Read[int64] for a count. It
// ends the test if the query fails or finds no row. Use a pointer type for a NULL.
func Read[T any](t testing.TB, db record.DB, sql string, args ...any) T {
	t.Helper()
	var value T
	if err := record.ScanRow(t.Context(), db, sql, args, &value); err != nil {
		t.Fatalf("%s: %v", sql, err)
	}
	return value
}
