package main

import (
	"database/sql"
	"io"
	"os"
	"testing"
)

// The name is printed when it's new, and not on every later run.
func TestRenamedColumn(t *testing.T) {
	app, _, _ := queryApp(t)
	path := app.path("example.db")
	db, err := sql.Open("sqlite", path)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = db.Close() }()
	exec := func(statement string) {
		t.Helper()
		if _, err := db.ExecContext(t.Context(), statement); err != nil {
			t.Fatal(err)
		}
	}
	original := os.Stderr
	defer func() { os.Stderr = original }()
	printed := func() string {
		t.Helper()
		file, err := os.CreateTemp(t.TempDir(), "stderr")
		if err != nil {
			t.Fatal(err)
		}
		defer func() { _ = file.Close() }()
		os.Stderr = file
		err = app.sqliteRecords(t.Context(), path, "db:generate", false)
		os.Stderr = original
		if err != nil {
			t.Fatal(err)
		}
		if _, err = file.Seek(0, io.SeekStart); err != nil {
			t.Fatal(err)
		}
		text, err := io.ReadAll(file)
		if err != nil {
			t.Fatal(err)
		}
		return string(text)
	}
	exec("CREATE TABLE items(id INTEGER PRIMARY KEY, key TEXT NOT NULL)")
	const want = "store/records.gen.go: Items.KeyColumn queries the column key, because the name Key is taken.\n"
	if got := printed(); got != want {
		t.Errorf("got %q, want %q", got, want)
	}
	exec("ALTER TABLE items ADD COLUMN name TEXT")
	if got := printed(); got != "" {
		t.Errorf("an unrelated change printed %q", got)
	}
}
