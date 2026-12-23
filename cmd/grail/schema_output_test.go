package main

import (
	"encoding/json"
	"os"
	"path/filepath"
	"testing"

	"github.com/mbriggs/grail/internal/testdb"
	"github.com/mbriggs/grail/schema"
)

func TestSchemaOutput(t *testing.T) {
	db := testdb.Postgres(t)
	if _, err := db.Exec(t.Context(), "CREATE TABLE shipments(id bigint PRIMARY KEY)"); err != nil {
		t.Fatal(err)
	}
	file, err := os.CreateTemp(t.TempDir(), "schema")
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = file.Close() }()
	original := os.Stdout
	func() {
		os.Stdout = file
		defer func() { os.Stdout = original }()
		if err := printSchema(t.Context(), db.Config().ConnString(), "public"); err != nil {
			t.Fatal(err)
		}
	}()
	if _, err := file.Seek(0, 0); err != nil {
		t.Fatal(err)
	}
	var tables []schema.Table
	if err := json.NewDecoder(file).Decode(&tables); err != nil || len(tables) != 1 || tables[0].Name != "shipments" {
		t.Fatal(tables, err)
	}
}

func TestReplaceGeneratedSource(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	root := sourceRoot(t, dir)
	p := filepath.Join(dir, "records.gen.go")
	for _, v := range []string{"package inventory\nvar Old int\n", "package inventory\n"} {
		if err := replaceFile(root, "records.gen.go", []byte(v), 0644); err != nil {
			t.Fatal(err)
		}
		//nolint:gosec // The path belongs to this test’s temporary directory.
		if data, err := os.ReadFile(p); err != nil || string(data) != v {
			t.Fatal(string(data), err)
		}
	}
}

func sourceRoot(t *testing.T, dir string) *os.Root {
	t.Helper()
	root, err := os.OpenRoot(dir)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if err := root.Close(); err != nil {
			t.Error(err)
		}
	})
	return root
}
