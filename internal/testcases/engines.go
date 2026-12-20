package testcases

import "testing"

// RunEngines keeps the engine labels stable for verification and trace replay.
// Each adapter supplies its own fixture to the same behavioral assertions.
func RunEngines(t *testing.T, postgres, sqlite func(*testing.T)) {
	t.Helper()
	if !sqliteOnly {
		t.Run("Postgres", postgres)
	}
	t.Run("SQLite", sqlite)
}
