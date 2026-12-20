package querydescribe

import (
	"database/sql"
	"path/filepath"
	"testing"

	_ "modernc.org/sqlite"
)

func TestDescribeWithoutExecuting(t *testing.T) {
	path := filepath.Join(t.TempDir(), "inventory.db")
	db, err := sql.Open("sqlite", path)
	if err != nil {
		t.Fatal(err)
	}
	defer func() {
		if closeErr := db.Close(); closeErr != nil {
			t.Error(closeErr)
		}
	}()
	if _, err = db.ExecContext(t.Context(), "CREATE TABLE items(id INTEGER PRIMARY KEY, name TEXT)"); err != nil {
		t.Fatal(err)
	}
	d, err := SQLite(path, "INSERT INTO items(name) VALUES(:name) RETURNING id; /* end */ -- done")
	if err != nil || len(d.Params) != 1 || d.Params[0].Name != ":name" || len(d.Columns) != 1 || d.Columns[0].Name != "id" {
		t.Fatal(d, err)
	}
	var count int
	if err = db.QueryRowContext(t.Context(), "SELECT count(*) FROM items").Scan(&count); err != nil || count != 0 {
		t.Fatal(count, err)
	}
	if _, err = SQLite(path, "SELECT id FROM items; SELECT name FROM items"); err == nil {
		t.Fatal("accepted multiple statements")
	}
}
