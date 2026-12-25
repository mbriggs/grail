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
	if err := os.Mkdir(filepath.Join(dir, "store"), 0700); err != nil {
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
		//nolint:gosec // Read the generated file in the test directory.
		b, err := os.ReadFile(filepath.Join(dir, "store/records.gen.go"))
		if err != nil {
			t.Fatal(err)
		}
		return string(b)
	}
}

func TestSQLiteQueryGeneration(t *testing.T) {
	t.Parallel()
	app, write, read := queryApp(t)
	path := app.path("example.db")
	db, err := sql.Open("sqlite", path)
	if err != nil {
		t.Fatal(err)
	}
	defer func() {
		if closeErr := db.Close(); closeErr != nil {
			t.Error(closeErr)
		}
	}()
	if _, err = db.ExecContext(t.Context(), "CREATE TABLE items(id INTEGER PRIMARY KEY, name TEXT NOT NULL)"); err != nil {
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
	if _, err := db.ExecContext(t.Context(), "ALTER TABLE items RENAME COLUMN name TO title"); err != nil {
		t.Fatal(err)
	}
	if err := generate(true); err == nil || !strings.Contains(err.Error(), "ListItems") || read() != old {
		t.Fatalf("invalidated query: %v", err)
	}
	if _, err := db.ExecContext(t.Context(), "ALTER TABLE items RENAME COLUMN title TO name"); err != nil {
		t.Fatal(err)
	}
	var n int
	if err := db.QueryRowContext(t.Context(), "SELECT count(*) FROM items").Scan(&n); err != nil || n != 0 {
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
	t.Parallel()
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
	for _, tc := range []struct{ sql, want string }{
		{"UPDATE items SET name=$1 WHERE id=$2", "requires named bindings"},
		{"UPDATE items SET name=@id WHERE id=@name", "edit.ID"},
		{"UPDATE items SET name=@wrong WHERE id=@id", "undeclared"},
		{"UPDATE items SET name=@name", "bindings"},
		{"UPDATE items SET name=@name WHERE id=$1", "either named or positional"},
	} {
		write("-- name: changeItem :exec\n-- params: edit Item\n" + tc.sql)
		if err := generate(); err == nil || !strings.Contains(err.Error(), tc.want) {
			t.Errorf("%s: want %q, got %v", tc.sql, tc.want, err)
		}
	}
}

func TestVoidFunction(t *testing.T) {
	t.Parallel()
	app, write, read := queryApp(t)
	db := testdb.Postgres(t)
	generate := func() error { return app.records(t.Context(), db.Config().ConnString(), false) }
	write("-- name: Lock :exec\n-- params: key int64\nSELECT pg_advisory_xact_lock(@key);\n-- name: Totals :one\n-- params:\n-- result: n int64\nSELECT count(*) AS n FROM pg_class;")
	if err := generate(); err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{"func Lock(ctx context.Context, db record.DB, key int64) error", "func Totals(ctx context.Context, db record.DB) (int64, error)"} {
		if !strings.Contains(read(), want) {
			t.Errorf("missing %s", want)
		}
	}
	// Dropping a value has to stay a mistake.
	write("-- name: Lock :exec\nSELECT pg_advisory_xact_lock(1), 2 AS n")
	if err := generate(); err == nil || !strings.Contains(err.Error(), "2 result columns") {
		t.Fatal(err)
	}
}

func TestQueryTopics(t *testing.T) {
	t.Parallel()
	app, write, read := queryApp(t)
	path := app.path("example.db")
	db, err := sql.Open("sqlite", path)
	if err != nil {
		t.Fatal(err)
	}
	defer func() {
		if closeErr := db.Close(); closeErr != nil {
			t.Error(closeErr)
		}
	}()
	if _, err = db.ExecContext(t.Context(), "CREATE TABLE items(id INTEGER PRIMARY KEY, name TEXT NOT NULL)"); err != nil {
		t.Fatal(err)
	}
	topic := func(name, src string) {
		t.Helper()
		if writeErr := os.WriteFile(app.path("store/"+name), []byte(src), 0600); writeErr != nil {
			t.Fatal(writeErr)
		}
	}
	generate := func(check bool) error { return app.sqliteRecords(t.Context(), path, "db:generate", check) }
	stale := func(want bool) {
		t.Helper()
		if file, staleErr := app.staleQueries(); staleErr != nil || (file != "") != want {
			t.Fatal("stale", file, staleErr)
		}
	}
	const count = "-- result: n int64\nSELECT count(*) AS n FROM items;"
	write("-- name: CountItems :one\n" + count)
	if err = generate(false); err != nil {
		t.Fatal(err)
	}
	stale(false)
	topic("fixture.sql", "not a query")
	stale(false)
	topic("search.queries.sql", "-- name: FoundItems :one\n"+count)
	stale(true)
	if err = generate(false); err != nil || !strings.Contains(read(), "func CountItems(") || !strings.Contains(read(), "func FoundItems(") {
		t.Fatal(err)
	}
	stale(false)
	old := read()

	topic("search.queries.sql", "\n-- name: CountItems :one\n"+count)
	err = generate(false)
	if err == nil || !strings.Contains(err.Error(), "queries.sql:1") || !strings.Contains(err.Error(), "search.queries.sql:2") || read() != old {
		t.Fatal(err)
	}
	topic("search.queries.sql", "-- name: FoundItems :one\nSELECT missing FROM items")
	if err = generate(false); err == nil || !strings.Contains(err.Error(), "search.queries.sql:1: FoundItems") {
		t.Fatal(err)
	}
	// A package can hold nothing but topics.
	if err = os.Remove(app.path("store/queries.sql")); err != nil {
		t.Fatal(err)
	}
	topic("search.queries.sql", "-- name: FoundItems :one\n"+count)
	if err = generate(true); err == nil || !strings.Contains(err.Error(), "*.queries.sql") {
		t.Fatal(err)
	}
	if err = generate(false); err != nil || strings.Contains(read(), "func CountItems(") {
		t.Fatal(err)
	}
	if err = os.Remove(app.path("store/search.queries.sql")); err != nil {
		t.Fatal(err)
	}
	stale(true)
}

func TestQueryInputStructs(t *testing.T) {
	t.Parallel()
	app, write, read := queryApp(t)
	path := app.path("example.db")
	db, err := sql.Open("sqlite", path)
	if err != nil {
		t.Fatal(err)
	}
	defer func() {
		if err := db.Close(); err != nil {
			t.Error(err)
		}
	}()
	if _, err := db.ExecContext(t.Context(), "CREATE TABLE items(id INTEGER PRIMARY KEY, name TEXT)"); err != nil {
		t.Fatal(err)
	}
	const defs = "package store\n" +
		"type Input struct { Title *string `db:\"name\"`; Skip bool `db:\"-\"` }\n" +
		"type Conflict struct { Name string; ID int64 }\n" +
		"type Duplicate struct { Label string `db:\"name\"`; Name string }\n" +
		"type BadTag struct { Title string `db:\"bad name\"` }\n" +
		"type Unsupported struct { Name chan int }\n" +
		"type Empty struct { ignored string }\n" +
		"type Embedded struct { Input }\n" +
		"type Scalar string\n"
	if err := os.WriteFile(app.path("store/input.go"), []byte(defs), 0600); err != nil {
		t.Fatal(err)
	}
	generate := func(params string) error {
		write("-- name: editItem :execrows\n-- params: " + params + "\nUPDATE items SET name=:name WHERE id=:id;")
		return app.sqliteRecords(t.Context(), path, "db:generate", false)
	}
	if err := generate("edit Input, id int64"); err != nil {
		t.Fatal(err)
	}
	old := read()
	for _, want := range []string{"edit Input, id int64", `sql.Named("name", edit.Title)`, `sql.Named("id", id)`} {
		if !strings.Contains(old, want) {
			t.Errorf("missing %s", want)
		}
	}
	for _, tc := range []struct{ params, want string }{
		{"edit Conflict, id int64", "edit.ID and id"},
		{"edit Input, other Input", "edit.Title and other.Title"},
		{"edit Input, edit int64", "duplicate parameter"},
		{"edit BadTag", "invalid SQL parameter"},
		{"edit Missing", "Missing"},
		{"edit Duplicate", "duplicate query field"},
		{"edit Empty", "no fields"},
		{"edit Embedded", "embedded"},
		{"edit Scalar", "concrete struct"},
		{"edit Unsupported, id int64", "edit.Name"},
		{"edit Input, owner int64", "unused parameter"},
		{"edit Input", "declaration for :id"},
	} {
		if err := generate(tc.params); err == nil || !strings.Contains(err.Error(), tc.want) {
			t.Errorf("%s: want %q, got %v", tc.params, tc.want, err)
		}
		if read() != old {
			t.Fatalf("%s replaced the working query", tc.params)
		}
	}
}

func TestServerQueryRefresh(t *testing.T) {
	t.Parallel()
	app, write, read := queryApp(t)
	app.env = map[string]string{"GRAIL_SQLITE_PATH": "shop.db", "GRAIL_ENV": "development"}
	path := app.path("shop.db")
	db, err := sql.Open("sqlite", path)
	if err != nil {
		t.Fatal(err)
	}
	if _, err = db.ExecContext(t.Context(), "CREATE TABLE items(id INTEGER PRIMARY KEY, name TEXT NOT NULL)"); err != nil {
		t.Fatal(err)
	}
	if err := db.Close(); err != nil {
		t.Fatal(err)
	}
	refresh := func() error { return app.refreshQueries(t.Context()) }
	write("-- name: lookupLabel :one\nSELECT name FROM items")
	if err := refresh(); err != nil {
		t.Fatal(err)
	}
	old := read()
	if !strings.Contains(old, "func lookupLabel(") {
		t.Fatal("missing private query")
	}
	app.env["GRAIL_SQLITE_PATH"] = "absent.db"
	if err := refresh(); err != nil {
		t.Fatalf("unchanged queries needed the database: %v", err)
	}
	app.env["GRAIL_SQLITE_PATH"] = "shop.db"
	write("-- name: lookupLabel :one\nSELECT missing FROM items")
	if files, err := app.checkedSources(); files != nil || err == nil || !strings.Contains(err.Error(), "changed during generation") {
		t.Fatalf("accepted snapshot for newer SQL: %v", err)
	}
	app.env["GRAIL_ENV"] = "production"
	if err := refresh(); err != nil || read() != old {
		t.Fatalf("production attempted generation: %v", err)
	}
	app.env["GRAIL_ENV"] = "development"
	if err := refresh(); err == nil || !strings.Contains(err.Error(), "missing") || read() != old {
		t.Fatalf("invalid edit: %v", err)
	}
	write("-- name: lookupLabel :one\nSELECT id FROM items")
	if err := refresh(); err != nil || read() == old {
		t.Fatalf("fresh edit: %v", err)
	}
	if err := os.Remove(app.path("store/queries.sql")); err != nil {
		t.Fatal(err)
	}
	if err := refresh(); err != nil || strings.Contains(read(), "func lookupLabel(") {
		t.Fatalf("deleted SQL: %v", err)
	}
}

func TestServerQueryStructRefresh(t *testing.T) {
	t.Parallel()
	app, write, read := queryApp(t)
	app.env = map[string]string{"GRAIL_SQLITE_PATH": "shop.db", "GRAIL_ENV": "development"}
	db, err := sql.Open("sqlite", app.path("shop.db"))
	if err != nil {
		t.Fatal(err)
	}
	if _, err := db.ExecContext(t.Context(), "CREATE TABLE items(id INTEGER PRIMARY KEY, name TEXT, unit TEXT)"); err != nil {
		t.Fatal(err)
	}
	if err := db.Close(); err != nil {
		t.Fatal(err)
	}
	write(`-- name: editItem :one
-- params: edit Input, id int64
-- into: Summary
UPDATE items SET name=:name, unit=:unit WHERE id=:id RETURNING name,unit;`)
	edit := func(types string) {
		t.Helper()
		if err := os.WriteFile(app.path("store/edit.go"), []byte("package store\n"+types), 0600); err != nil {
			t.Fatal(err)
		}
	}
	const input = "type Input struct { A string `db:\"name\"`; B string `db:\"unit\"` }\n"
	const result = "type Summary struct { Name, Unit string }\n"
	edit(input + result)
	refresh := func() error { return app.refreshQueries(t.Context()) }
	if err := refresh(); err != nil {
		t.Fatal(err)
	}
	initial := read()
	app.env["GRAIL_SQLITE_PATH"] = "unavailable.db"
	edit(strings.Replace(input, `db:"name"`, `db:"name" form:"display"`, 1) + result + "func unrelated() {}\n")
	if err := refresh(); err != nil || read() != initial {
		t.Fatalf("unrelated edit refreshed SQL: %v", err)
	}
	app.env["GRAIL_SQLITE_PATH"] = "shop.db"
	edit(result)
	if err := refresh(); err == nil || !strings.Contains(err.Error(), "Input") || read() != initial {
		t.Fatalf("accepted deletion of a bound type: %v", err)
	}
	const swapped = "type Input struct { A string `db:\"unit\"`; B string `db:\"name\"` }\n"
	edit(swapped + result)
	if err := refresh(); err != nil || !strings.Contains(read(), `sql.Named("name", edit.B)`) {
		t.Fatalf("missed a tag-only edit: %v", err)
	}
	old := read()
	edit(swapped + "type Summary struct { Name string }\n")
	if err := refresh(); err == nil || !strings.Contains(err.Error(), "unit") || read() != old {
		t.Fatalf("lost the working scanner: %v", err)
	}
	edit(swapped + "type Summary struct { Name string; Pack string `db:\"unit\"` }\n")
	if err := refresh(); err != nil || !strings.Contains(read(), "&result.Pack") {
		t.Fatalf("missed repaired scanner: %v", err)
	}
}

func TestQueryResultStructs(t *testing.T) {
	t.Parallel()
	app, write, read := queryApp(t)
	path := app.path("shop.db")
	db, err := sql.Open("sqlite", path)
	if err != nil {
		t.Fatal(err)
	}
	defer func() {
		if closeErr := db.Close(); closeErr != nil {
			t.Error(closeErr)
		}
	}()
	if _, err := db.ExecContext(t.Context(), "CREATE TABLE items(id INTEGER PRIMARY KEY, name TEXT NOT NULL)"); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(app.path("store/report.go"), []byte("package store\ntype Summary struct {Count int64; Title string `db:\"name\"`}\n"), 0600); err != nil {
		t.Fatal(err)
	}
	generate := func() error { return app.sqliteRecords(t.Context(), path, "db:generate", false) }
	write(`-- name: itemReport :many
-- into: Summary
SELECT name,count(*) AS count FROM items GROUP BY name;
-- name: findItem :one
-- into: Item
SELECT name,id FROM items WHERE id=1;`)
	if err := generate(); err != nil {
		t.Fatal(err)
	}
	src := read()
	for _, want := range []string{
		"record.Query[Summary]",
		"return []any{&result.Title, &result.Count}",
		"record.Query[Item]",
		"return []any{&result.Name, &result.ID}",
		"Snapshot: snapshotItem",
	} {
		if !strings.Contains(src, want) {
			t.Fatalf("missing %s", want)
		}
	}
	for _, tc := range []struct{ statement, want string }{
		{"-- into: Summary\nSELECT name FROM items", "Count"},
		{"-- into: Item\nSELECT id FROM items", "Name"},
		{"-- into: Summary\nSELECT name,name FROM items", "duplicate"},
		{"-- into: Summary\nSELECT id AS name, name AS count FROM items", "int64"},
		{"-- into: Missing\nSELECT id FROM items", "Missing"},
	} {
		write("-- name: itemReport :many\n" + tc.statement)
		if err := generate(); err == nil || !strings.Contains(err.Error(), tc.want) {
			t.Fatalf("%s: %v", tc.statement, err)
		}
	}
}

func TestQueryOnlyPackage(t *testing.T) {
	t.Parallel()
	app, write, read := queryApp(t)
	if err := os.WriteFile(app.path("grail.json"), []byte(`{"records":[{"package":"main","output":"store/records.gen.go","tables":[]},{"package":"inventory","output":"inventory/records.gen.go"}]}`), 0600); err != nil {
		t.Fatal(err)
	}
	path := app.path("example.db")
	db, err := sql.Open("sqlite", path)
	if err != nil {
		t.Fatal(err)
	}
	defer func() {
		if closeErr := db.Close(); closeErr != nil {
			t.Error(closeErr)
		}
	}()
	if _, err = db.ExecContext(t.Context(), "CREATE TABLE items(id INTEGER PRIMARY KEY)"); err != nil {
		t.Fatal(err)
	}
	generate := func(check bool) error { return app.sqliteRecords(t.Context(), path, "db:generate", check) }
	if err := generate(false); err == nil || !strings.Contains(err.Error(), "store/queries.sql") {
		t.Fatalf("missing query source: %v", err)
	}
	write("-- name: itemCount :one\n-- result: total int64\nSELECT count(*) AS total FROM items;")
	if err := generate(false); err != nil {
		t.Fatal(err)
	}
	src := read()
	if !strings.Contains(src, "package main") || !strings.Contains(src, "func itemCount(") || strings.Contains(src, "type Item struct") {
		t.Fatal(src)
	}
	if err := generate(true); err != nil {
		t.Fatal(err)
	}
}
