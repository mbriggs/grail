package database

import (
	"testing"

	"github.com/mbriggs/grail/record/sqlite"
	"github.com/mbriggs/grail/testdb"
	_ "modernc.org/sqlite"
)

func TestRepairCounts(t *testing.T) {
	t.Chdir(t.TempDir())
	db := testdb.SQLite(t, Migrations)
	if _, err := db.ExecContext(t.Context(), "DROP TRIGGER move_message"); err != nil {
		t.Fatal(err)
	}
	if err := EnsureMessageCounts(t.Context(), sqlite.Wrap(db)); err != nil {
		t.Fatal(err)
	}
	if _, err := db.ExecContext(t.Context(), "DROP TRIGGER move_message"); err != nil {
		t.Fatal(err)
	}
}
