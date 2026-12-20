package database

import (
	"os"
	"testing"

	"github.com/mbriggs/grail/testdb"
	_ "modernc.org/sqlite"
)

func TestRepairCounts(t *testing.T) {
	db := testdb.SQLite(t, os.DirFS("migrate"))
	if _, err := db.ExecContext(t.Context(), "DROP TRIGGER move_message"); err != nil {
		t.Fatal(err)
	}
	if err := EnsureMessageCounts(t.Context(), db); err != nil {
		t.Fatal(err)
	}
	if _, err := db.ExecContext(t.Context(), "DROP TRIGGER move_message"); err != nil {
		t.Fatal(err)
	}
}
