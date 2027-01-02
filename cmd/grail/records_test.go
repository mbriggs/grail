package main

import (
	"database/sql"
	"errors"
	"fmt"
	"io"
	"os"
	"strings"
	"testing"

	"github.com/mbriggs/grail/migrate"
)

// A renamed column or a lock that doesn't work is printed when it's new, and not on every later run.
func TestGeneratedNotesPrintOnce(t *testing.T) {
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
	exec("ALTER TABLE items ADD COLUMN lock_version INTEGER")
	const warning = "warning: items.lock_version: optimistic locking disabled (column must be NOT NULL)\n"
	if got := printed(); got != warning {
		t.Errorf("got %q, want %q", got, warning)
	}
	// The end of the other table's name isn't this table's warning.
	exec("CREATE TABLE tems(id INTEGER PRIMARY KEY, lock_version INTEGER)")
	if got := printed(); !strings.Contains(got, "warning: tems.lock_version") || strings.Contains(got, "warning: items.") {
		t.Errorf("printed %q", got)
	}
	exec("ALTER TABLE items ADD COLUMN color TEXT")
	if got := printed(); got != "" {
		t.Errorf("an unrelated change printed %q", got)
	}
}

func TestFailureShowsTheDetail(t *testing.T) {
	refused := &migrate.ScriptError{Err: errors.New("cannot drop"), Detail: "pets depends on it", Line: 3}
	if got := failure(fmt.Errorf("up 2_drop.sql: %w", refused)); got != "up 2_drop.sql: line 3: cannot drop\nDETAIL: pets depends on it" {
		t.Error(got)
	}
	if got := failure(io.EOF); got != "EOF" {
		t.Error(got)
	}
}
