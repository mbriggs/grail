package main

import (
	"bytes"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/mbriggs/grail/internal/sqlitefile"
	"github.com/mbriggs/grail/internal/testcases"
)

func TestSQLiteGeneration(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	app := cli{dir: dir, env: map[string]string{"DATABASE_URL": ""}}
	path := filepath.Join(t.TempDir(), "stock ?#.db")
	if err := app.run(t.Context(), []string{"db:generate", "--sqlite", path}); err == nil {
		t.Fatal("accepted missing file")
	}
	if _, err := os.Stat(path); !os.IsNotExist(err) {
		t.Fatal("created file during inspection")
	}
	sql := func(query string) {
		t.Helper()
		db, err := sqlitefile.Open(path, false)
		if err != nil {
			t.Fatal(err)
		}
		defer testcases.Close(t, db)
		if _, err := db.ExecContext(t.Context(), query); err != nil {
			t.Fatal(err)
		}
	}
	sql("CREATE TABLE products(id integer primary key,name text not null);")
	args := []string{"db:generate", "--sqlite", path}
	if err := app.run(t.Context(), args); err != nil {
		t.Fatal(err)
	}
	check := append(args, "--check") //nolint:gocritic // The test builds a separate variant of the input.
	if err := app.run(t.Context(), check); err != nil {
		t.Fatal(err)
	}
	const file = "domain/records.gen.go"
	old, err := readSource(dir, file)
	if err != nil || !bytes.Contains(old, []byte("record.Table[Product]")) {
		t.Fatal(err, string(old))
	}
	sql("ALTER TABLE products ADD COLUMN notes text")
	if err := app.run(t.Context(), check); err == nil {
		t.Fatal("missed schema drift")
	}
	if got, err := readSource(dir, file); err != nil || !bytes.Equal(old, got) {
		t.Fatal("check modified source")
	}
	if err := app.run(t.Context(), []string{"db:inspect", "--namespace", "public", "--sqlite", path}); err == nil {
		t.Fatal("accepted conflicting database options")
	}
}

func TestSQLitePackageBoundary(t *testing.T) {
	t.Parallel()
	app := cli{dir: t.TempDir(), env: map[string]string{"DATABASE_URL": ""}}
	path := app.path("chat.db")
	db, err := sqlitefile.Open(path, false)
	if err != nil {
		t.Fatal(err)
	}
	defer testcases.Close(t, db)
	if _, err := db.ExecContext(t.Context(), `
CREATE TABLE rooms(id INTEGER PRIMARY KEY);
CREATE TABLE users(id INTEGER PRIMARY KEY);
CREATE TABLE memberships(id INTEGER PRIMARY KEY,
  room_id INTEGER NOT NULL REFERENCES rooms(id),
  user_id INTEGER NOT NULL REFERENCES users(id));`); err != nil {
		t.Fatal(err)
	}
	config := func(extra string) {
		t.Helper()
		data := `{"records":[
			{"package":"rooms","output":"rooms/records.gen.go","tables":["rooms"]},
			{"package":"people","output":"people/records.gen.go"` + extra + `}]}`
		if err := os.WriteFile(app.path("grail.json"), []byte(data), 0600); err != nil {
			t.Fatal(err)
		}
	}
	read := func(pkg string) []byte {
		t.Helper()
		data, err := os.ReadFile(app.path(pkg + "/records.gen.go"))
		if err != nil {
			t.Fatal(err)
		}
		return data
	}
	args := []string{"db:generate", "--sqlite", path}
	config(`,"associations":true`)
	if err := app.run(t.Context(), args); err != nil {
		t.Fatal(err)
	}
	rooms, people := read("rooms"), read("people")
	if !bytes.Contains(people, []byte("Membership.User")) || !bytes.Contains(people, []byte("RoomID")) ||
		bytes.Contains(people, []byte("Membership.Room")) || bytes.Contains(rooms, []byte("Room.Memberships")) {
		t.Fatal("expected a local user association and a scalar room key")
	}
	config(`,"associations":false`)
	if err := app.run(t.Context(), args); err != nil {
		t.Fatal(err)
	}
	flat := read("people")
	if bytes.Contains(flat, []byte("Membership.User")) || !bytes.Contains(flat, []byte("UserID")) {
		t.Fatal("expected scalar foreign key without an association")
	}
	config(`,"associations":false,"through":[{"owner":"users","via":"Memberships","source":"Room"}]`)
	if err := app.run(t.Context(), args); err == nil || !strings.Contains(err.Error(), "through") {
		t.Fatalf("expected through conflict, got %v", err)
	}
	config("")
	if err := app.run(t.Context(), append(args, "--check")); err != nil {
		t.Fatal(err)
	}
	if !bytes.Contains(flat, []byte("record.Table[Membership]")) || !bytes.Equal(read("rooms"), rooms) {
		t.Fatal("changing associations should only affect the selected package")
	}
	config(`,"associations":true,"tables":[]`)
	if err := app.run(t.Context(), args); err == nil || !strings.Contains(err.Error(), "associations") {
		t.Fatalf("invalid query-only package: %v", err)
	}
	if !bytes.Equal(read("people"), flat) {
		t.Fatal("overwrote valid records after configuration error")
	}
	config(`,"associations":true`)
	if err := app.run(t.Context(), args); err != nil {
		t.Fatal(err)
	}
	if _, err := db.ExecContext(t.Context(), "ALTER TABLE rooms ADD COLUMN rating INTEGER"); err != nil {
		t.Fatal(err)
	}
	// A bad path in the second package must leave the first output untouched.
	config(`,"through":[{"owner":"users","via":"Memberships","source":"Room"}]`)
	if err := app.run(t.Context(), args); err == nil || !strings.Contains(err.Error(), "unknown association Room on memberships") {
		t.Fatalf("expected an unresolved through path, got %v", err)
	}
	if !bytes.Equal(rooms, read("rooms")) || !bytes.Equal(people, read("people")) {
		t.Fatal("partial regeneration after a broken path")
	}
	config(`,"associations":true`)
	// Even unchanged output can conflict with a new declaration. Check
	// the second package before publishing changes to the first.
	code := func(source string) {
		t.Helper()
		if err := os.WriteFile(app.path("people/local.go"), []byte("package people\n"+source), 0600); err != nil {
			t.Fatal(err)
		}
	}
	for name, decl := range map[string]string{
		"snapshotUser": "func snapshotUser() {}",
		"opsUser":      "type opsUser struct{}",
		"draftUser":    "var first, draftUser int",
		"User":         "const User = 1",
	} {
		code(decl)
		if err := app.run(t.Context(), args); err == nil || !strings.Contains(err.Error(), name) || !strings.Contains(err.Error(), "local.go") {
			t.Fatalf("expected collision for %s, got %v", name, err)
		}
		if !bytes.Equal(rooms, read("rooms")) || !bytes.Equal(people, read("people")) {
			t.Fatal("partial regeneration after a name conflict")
		}
	}
	for name, src := range map[string]string{
		"other_test.go": "package people_test\ntype User int",
		"inactive.go":   "//go:build grail_unused && !grail_unused\n\npackage people\ntype User int",
	} {
		if err := os.WriteFile(app.path("people/"+name), []byte(src), 0600); err != nil {
			t.Fatal(err)
		}
	}
	code("func (User) snapshotUser() { var draftUser int; _ = draftUser }")
	if err := app.run(t.Context(), args); err != nil {
		t.Fatal(err)
	}
	if !bytes.Contains(read("rooms"), []byte("Rating")) || !bytes.Equal(people, read("people")) {
		t.Fatal("expected only rooms to change")
	}
	code("type User int")
	if err := app.run(t.Context(), append(args, "--check")); err == nil || !strings.Contains(err.Error(), "User") {
		t.Fatalf("check missed name conflict on unchanged output: %v", err)
	}
}

func TestSQLiteCLI(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	env := map[string]string{
		"GRAIL_ENV":    "development",
		"DATABASE_URL": "postgres://unused.invalid/grail",
	}
	app := cli{dir: dir, env: env}
	ctx := t.Context()
	file := "inventory.db"
	grail := func(args ...string) {
		t.Helper()
		if args[0] != "g" {
			args = append(args, "--sqlite", file)
		}
		if err := app.run(ctx, args); err != nil {
			t.Fatalf("%q: %v", args, err)
		}
	}
	env["GRAIL_SQLITE_PATH"] = file
	grail("g", "model", "Product", "name:string:uniq", "photo:binary")
	if err := app.run(ctx, []string{"jobs:processes", "extra"}); err == nil || !strings.Contains(err.Error(), "SQLite jobs") {
		t.Fatal(err)
	}
	env["GRAIL_SQLITE_PATH"] = ""
	grail("g", "migration", "--sqlite", "AddStockToProducts", "stock:integer:index", "rate:decimal", "quantity:numeric")
	if err := os.WriteFile(filepath.Join(dir, "db/seeds.sql"), []byte("INSERT INTO products(name,created_at,updated_at) VALUES('Mug',CURRENT_TIMESTAMP,CURRENT_TIMESTAMP)"), 0600); err != nil {
		t.Fatal(err)
	}
	grail("db:prepare")
	grail("db:prepare")
	grail("db:check")
	grail("db:generate", "--check")
	data, err := readSource(dir, "db/schema.sql")
	if !bytes.Contains(data, []byte(`"rate" TEXT`)) || !bytes.Contains(data, []byte(`"quantity" NUMERIC`)) {
		t.Fatal(string(data), err)
	}
	if err != nil || !bytes.Contains(data, []byte("INTEGER PRIMARY KEY AUTOINCREMENT")) || !bytes.Contains(data, []byte("BLOB")) || bytes.Contains(data, []byte("Mug")) {
		t.Fatal(string(data), err)
	}
	grail("db:rollback")
	grail("db:migrate:status")
	grail("db:version")
	if err = app.run(ctx, []string{"db:check", "--sqlite", file}); err == nil {
		t.Fatal("missing pending migration")
	}
	grail("db:forward")
	grail("db:migrate:redo", "--step", "1")
	// A query for the column that a rollback drops must not make the rollback fail.
	queries := filepath.Join(dir, "domain/queries.sql")
	if err = os.WriteFile(queries, []byte("-- name: Stocked :many\n-- result: name string\nSELECT name FROM products WHERE stock > 0;"), 0600); err != nil {
		t.Fatal(err)
	}
	grail("db:generate")
	written, err := readSource(dir, "domain/records.gen.go")
	if err != nil {
		t.Fatal(err)
	}
	for _, undo := range [][]string{{"db:rollback"}, {"db:migrate:down", "--version", latestVersion(t, app)}} {
		grail(undo...)
		if after, readErr := readSource(dir, "domain/records.gen.go"); readErr != nil || !bytes.Equal(written, after) {
			t.Fatal(undo, "changed the records", readErr)
		}
		grail("db:migrate")
	}
	grail("db:migrate:redo")
	if err = os.WriteFile(queries, []byte("-- name: Broken :many\nSELECT missing FROM products;"), 0600); err != nil {
		t.Fatal(err)
	}
	if err = app.run(ctx, []string{"db:migrate:redo", "--sqlite", file}); err == nil || !strings.Contains(err.Error(), "record generation failed") {
		t.Fatal(err)
	}
	if err = os.Remove(queries); err != nil {
		t.Fatal(err)
	}
	grail("db:generate")
	grail("db:schema:dump")
	file = "restored.db"
	grail("db:schema:load")
	grail("db:check")
	grail("db:seed")
	grail("db:generate", "--check")
	grail("db:migrate", "--version", "0", "--dump=false")
	grail("db:migrate")
	grail("db:check")
}

func TestSchemaDumpSetting(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	app := cli{dir: dir, env: map[string]string{"GRAIL_ENV": "development", "GRAIL_SQLITE_PATH": "shop.sqlite"}}
	if err := os.WriteFile(filepath.Join(dir, "grail.json"), []byte(`{"schema_dump": false, "records": [{"package": "domain", "output": "domain/records.gen.go"}]}`), 0600); err != nil {
		t.Fatal(err)
	}
	generated := app.path("domain/records.gen.go")
	if err := app.run(t.Context(), []string{"db:migrate"}); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(generated); !os.IsNotExist(err) {
		t.Fatal("generated records without a migration", err)
	}
	for _, args := range [][]string{{"g", "model", "Product", "name:string"}, {"db:migrate"}} {
		if err := app.run(t.Context(), args); err != nil {
			t.Fatal(args, err)
		}
	}
	if src, err := readSource(dir, "domain/records.gen.go"); err != nil || !bytes.Contains(src, []byte("type Product struct")) {
		t.Fatal("skipped the records too", err)
	}
	if _, err := os.Stat(app.path("db/schema.sql")); !os.IsNotExist(err) {
		t.Fatal("wrote the schema", err)
	}
	if err := app.run(t.Context(), []string{"db:schema:dump"}); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(app.path("db/schema.sql")); err != nil {
		t.Fatal("refused to write the schema when asked", err)
	}
}

func TestSQLiteEmptyMigration(t *testing.T) {
	t.Parallel()
	ctx := t.Context()
	dir := t.TempDir()
	app := cli{dir: dir, env: map[string]string{"GRAIL_ENV": "development", "GRAIL_SQLITE_PATH": "shop.sqlite"}}
	snapshot := filepath.Join(dir, "db/schema.sql")
	body := []byte("CREATE TABLE products(id INTEGER PRIMARY KEY);")
	if err := os.MkdirAll(filepath.Dir(snapshot), 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(snapshot, body, 0600); err != nil {
		t.Fatal(err)
	}
	if err := app.run(ctx, []string{"db:migrate"}); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(filepath.Join(dir, "shop.sqlite")); !os.IsNotExist(err) {
		t.Fatalf("empty plan created a database: %v", err)
	}
	if got, err := readSource(dir, "db/schema.sql"); err != nil || !bytes.Equal(got, body) {
		t.Fatalf("pending snapshot changed: %q, %v", got, err)
	}
	if err := app.run(ctx, []string{"db:prepare"}); err != nil {
		t.Fatal(err)
	}
	if got, err := readSource(dir, "domain/records.gen.go"); err != nil || !bytes.Contains(got, []byte("type Product struct")) {
		t.Fatalf("prepare did not generate products from the snapshot: %v", err)
	}
}

func TestSQLiteBackup(t *testing.T) {
	t.Parallel()
	app := cli{dir: t.TempDir(), env: map[string]string{"GRAIL_SQLITE_PATH": "", "DATABASE_URL": "invalid"}}
	run := func(args ...string) error {
		return app.run(t.Context(), append([]string{"db:backup"}, args...))
	}
	const source, target = "shop ?#.db", "copy ?#.db"
	for _, args := range [][]string{
		{target},
		{"--sqlite", source},
		{"--sqlite", source, ""},
		{"--sqlite", source, target, target},
	} {
		if err := run(args...); err == nil || !strings.Contains(err.Error(), "usage: grail db:backup") {
			t.Fatalf("expected usage for %q, got %v", args, err)
		}
	}
	if err := run("--sqlite", source, target); err == nil {
		t.Fatal("backed up a missing source")
	}
	if files, err := os.ReadDir(app.dir); err != nil || len(files) != 0 {
		t.Fatalf("created files on failure: %v, %v", files, err)
	}
	db, err := sqlitefile.Open(app.path(source), false)
	if err != nil {
		t.Fatal(err)
	}
	defer testcases.Close(t, db)
	if _, execErr := db.ExecContext(t.Context(), "CREATE TABLE products(id INTEGER PRIMARY KEY); INSERT INTO products VALUES(42)"); execErr != nil {
		t.Fatal(execErr)
	}
	app.env["GRAIL_SQLITE_PATH"] = "wrong.db"
	if runErr := run("--sqlite", source, target); runErr != nil {
		t.Fatal(runErr)
	}
	var mode string
	if scanErr := db.QueryRowContext(t.Context(), "PRAGMA journal_mode").Scan(&mode); scanErr != nil || mode != "delete" {
		t.Fatal("backup changed source journal mode", mode, scanErr)
	}
	copyDB, err := sqlitefile.OpenExisting(app.path(target), true)
	if err != nil {
		t.Fatal(err)
	}
	defer testcases.Close(t, copyDB)
	var id int
	if err := copyDB.QueryRowContext(t.Context(), "SELECT id FROM products").Scan(&id); err != nil || id != 42 {
		t.Fatal(id, err)
	}
	app.env["GRAIL_SQLITE_PATH"] = source
	for _, suffix := range []string{"", "-wal", "-shm", "-journal"} {
		name := "taken" + suffix
		if err := os.WriteFile(app.path(name), []byte("existing"), 0600); err != nil {
			t.Fatal(err)
		}
		if err := run("taken"); !errors.Is(err, os.ErrExist) {
			t.Fatal("reused destination", name, err)
		}
		if data, err := os.ReadFile(app.path(name)); err != nil || string(data) != "existing" {
			t.Fatal("changed existing file", name, err)
		}
		if err := os.Remove(app.path(name)); err != nil {
			t.Fatal(err)
		}
	}
}

func TestSQLiteBeforeNew(t *testing.T) {
	t.Parallel()
	root, err := filepath.Abs("../..")
	if err != nil {
		t.Fatal(err)
	}
	app := cli{dir: t.TempDir(), env: map[string]string{"GRAIL_ROOT": root, "GRAIL_SQLITE_PATH": "", "GOWORK": "off"}}
	if runErr := app.run(t.Context(), []string{"--sqlite", "new", "blog"}); runErr != nil {
		t.Fatal(runErr)
	}
	boot, err := os.ReadFile(app.path("blog/internal/boot/database.go"))
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Contains(boot, []byte("sqlite.OpenPool(")) {
		t.Fatal("--sqlite new did not generate SQLite database startup")
	}
}

func TestSQLiteLauncherEnvironment(t *testing.T) {
	t.Parallel()
	for _, env := range []string{"../other", "/tmp/path", "nested/name", ".", ".."} {
		app := cli{dir: t.TempDir(), env: map[string]string{"GRAIL_ENV": env, "GRAIL_SQLITE_PATH": ""}}
		if err := app.run(t.Context(), []string{"--sqlite", "db:check"}); err == nil || !strings.Contains(err.Error(), "GRAIL_SQLITE_PATH") {
			t.Errorf("env %q: %v", env, err)
		}
	}
}

func latestVersion(t *testing.T, app cli) string {
	t.Helper()
	names := migrationNames(t, app)
	version, _, _ := strings.Cut(filepath.Base(names[len(names)-1]), "_")
	return version
}
