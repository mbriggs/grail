package main

import (
	"database/sql"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/mbriggs/grail/internal/testdb"
)

func queryApp(t *testing.T) (cli, func(string), func() string) {
	t.Helper()
	dir := t.TempDir()
	if err := os.Mkdir(filepath.Join(dir, "store"), 0755); err != nil {
		t.Fatal(err)
	}
	write := func(name, data string) {
		t.Helper()
		if err := os.WriteFile(filepath.Join(dir, name), []byte(data), 0600); err != nil {
			t.Fatal(err)
		}
	}
	write("grail.json", `{"records":[{"package":"store","output":"store/records.gen.go"}]}`)
	return cli{dir: dir}, func(src string) { write("store/queries.sql", src) }, func() string {
		b, err := os.ReadFile(filepath.Join(dir, "store/records.gen.go"))
		if err != nil {
			t.Fatal(err)
		}
		return string(b)
	}
}

func TestSQLiteQueryGeneration(t *testing.T) {
	app, write, read := queryApp(t)
	path := app.path("example.db")
	db, err := sql.Open("sqlite", path)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	if _, err = db.Exec("CREATE TABLE items(id INTEGER PRIMARY KEY, name TEXT NOT NULL)"); err != nil {
		t.Fatal(err)
	}
	generate := func(check bool) error { return app.sqliteRecords(t.Context(), path, "db:generate", check) }
	const queries = `-- name: ListItems :many
-- params: min int64
-- result: id int64, total int64
SELECT id,name,count(*) AS total FROM items WHERE id>:min OR id=:min GROUP BY id;
-- A write with a scalar result.
-- name: AddItem :one
-- params: name string
-- result: id int64
INSERT INTO items(name) VALUES (:name) RETURNING id;
-- name: ClearItems :execrows
DELETE FROM items;
-- name: SeedItems :exec
INSERT INTO items(name) VALUES ('abc');`
	write(queries)
	if err := generate(false); err != nil {
		t.Fatal(err)
	}
	old := read()
	if !strings.Contains(old, "func ListItems(") {
		t.Fatal("missing query function")
	}
	if err := generate(true); err != nil {
		t.Fatal(err)
	}
	write(strings.Replace(queries, "GROUP BY id", "GROUP BY id ORDER BY id", 1))
	if err := generate(true); err == nil || !strings.Contains(err.Error(), "store/queries.sql") || read() != old {
		t.Fatalf("SQL edit missed or overwritten: %v", err)
	}
	write(queries)
	if _, err := db.Exec("ALTER TABLE items RENAME COLUMN name TO title"); err != nil {
		t.Fatal(err)
	}
	if err := generate(true); err == nil || !strings.Contains(err.Error(), "ListItems") || read() != old {
		t.Fatalf("invalidated query: %v", err)
	}
	if _, err := db.Exec("ALTER TABLE items RENAME COLUMN title TO name"); err != nil {
		t.Fatal(err)
	}
	var n int
	if err := db.QueryRow("SELECT count(*) FROM items").Scan(&n); err != nil || n != 0 {
		t.Fatalf("generation executed inserts: %d, %v", n, err)
	}
	for _, tc := range []struct{ src, want string }{
		{"-- name: Bad :one\nSELECT nonexistent FROM items", "nonexistent"},
		{"-- name: Bad :one\nSELECT count(*) AS total FROM items", "total"},
		{"-- name: Bad :one\nSELECT name,name FROM items", "Name"},
		{"-- name: Bad :one\nSELECT name FROM items WHERE id=:id", "id"},
		{"-- name: Bad :one\nSELECT name FROM items; DELETE FROM items", "statement"},
		{"-- name: Items :exec\nDELETE FROM items", "Items"},
		{"-- name: Bad :exec\nSELECT name FROM items", "column"},
		{"-- name: Bad :one\n-- result: name int64\nSELECT name FROM items", "string"},
	} {
		write(tc.src)
		if err := generate(false); err == nil || !strings.Contains(err.Error(), tc.want) {
			t.Errorf("%s: expected %q, got %v", tc.src, tc.want, err)
		}
		if read() != old {
			t.Fatal("failed generation replaced previous output")
		}
	}
	if err := os.Remove(app.path("store/queries.sql")); err != nil {
		t.Fatal(err)
	}
	if err := generate(true); err == nil || read() != old {
		t.Fatal("check missed or changed stale query output")
	}
	if err := generate(false); err != nil || strings.Contains(read(), "func ListItems(") {
		t.Fatalf("removing queries: %v", err)
	}
}

func TestPostgresQueryGeneration(t *testing.T) {
	app, write, read := queryApp(t)
	db := testdb.Postgres(t)
	ctx := t.Context()
	if _, err := db.Exec(ctx, "CREATE TABLE items(id bigint PRIMARY KEY, name text NOT NULL)"); err != nil {
		t.Fatal(err)
	}
	generate := func() error { return app.records(ctx, db.Config().ConnString(), false) }
	write(`-- name: LookupItem :one
-- params: id
SELECT name FROM items WHERE id=$1;
-- name: RemoveItem :execrows
-- params: id
DELETE FROM items WHERE id=$1;`)
	if err := generate(); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(read(), "id int64) (*string, error)") {
		t.Fatal("expected inferred bigint parameter and nullable text")
	}
	write("-- name: Bad :one\n-- params: id string\nSELECT name FROM items WHERE id=$1")
	if err := generate(); err == nil || !strings.Contains(err.Error(), "int64") {
		t.Fatalf("parameter mismatch: %v", err)
	}
}
