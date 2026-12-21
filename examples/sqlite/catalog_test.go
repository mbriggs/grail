package sqlite

import (
	"bytes"
	"database/sql"
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/mbriggs/grail/examples/sqlite/inventory"
	"github.com/mbriggs/grail/internal/testcases"
	"github.com/mbriggs/grail/migrate"
	orm "github.com/mbriggs/grail/record/sqlite"
	"github.com/mbriggs/grail/recordgen"
	"github.com/mbriggs/grail/schema/sqlite"
)

func TestNativeCatalog(t *testing.T) {
	t.Parallel()
	ctx := t.Context()
	db, err := sql.Open("sqlite", ":memory:")
	if err != nil {
		t.Fatal(err)
	}
	defer testcases.Close(t, db)
	db.SetMaxOpenConns(1)
	_, err = db.ExecContext(ctx, `
 CREATE TABLE parents(a TEXT,b INTEGER,PRIMARY KEY(b,a)) WITHOUT ROWID,STRICT;
 CREATE TABLE children(id INTEGER PRIMARY KEY, y INTEGER,x TEXT DEFAULT 'yes',
  n INTEGER GENERATED ALWAYS AS (length(x)) STORED,
  m INTEGER AS (n+1), FOREIGN KEY(y,x) REFERENCES parents ON DELETE CASCADE);
 CREATE UNIQUE INDEX active ON children(lower(x),y DESC) WHERE y IS NOT NULL;
 CREATE TABLE descending(id INTEGER PRIMARY KEY DESC);
 CREATE TABLE nullable(name TEXT PRIMARY KEY);
 CREATE VIEW overview AS SELECT x,y FROM children;`)
	if err != nil {
		t.Fatal(err)
	}
	tables, err := sqlite.Inspect(ctx, db)
	if err != nil {
		t.Fatal(err)
	}
	if len(tables) != 5 {
		t.Fatal(tables)
	}
	c, d, n, v, p := tables[0], tables[1], tables[2], tables[3], tables[4]
	if !p.Strict || !p.WithoutRowID || !slices.Equal(p.PrimaryKey, []string{"b", "a"}) || p.Columns[0].Nullable || p.Columns[1].Identity != "" {
		t.Fatal(p)
	}
	if c.Columns[0].Nullable || c.Columns[0].Identity != "by default" || c.Columns[2].Default != "'yes'" || c.Columns[3].Generated != "stored" || c.Columns[4].Generated != "virtual" {
		t.Fatal(c)
	}
	if d.Columns[0].Identity != "" || !n.Columns[0].Nullable || v.Kind != "view" {
		t.Fatal(d, n, v)
	}
	if len(c.ForeignKeys) != 1 || len(c.Indexes) != 1 {
		t.Fatal(c)
	}
	fk, idx := c.ForeignKeys[0], c.Indexes[0]
	if !slices.Equal(fk.Columns, []string{"y", "x"}) || !slices.Equal(fk.ReferencedColumns, p.PrimaryKey) || fk.OnDelete != "CASCADE" {
		t.Fatal(fk)
	}
	if !idx.Partial || !idx.Unique || !slices.Equal(idx.Columns, []string{"", "y"}) || !strings.Contains(idx.Definition, "lower(x)") {
		t.Fatal(idx)
	}
	src, err := recordgen.SQLite.Generate("test", tables, recordgen.Options{Associations: true})
	if err != nil {
		t.Fatal(err)
	}
	if bytes.Contains(src, []byte("func (opsOverview) Create(")) || !bytes.Contains(src, []byte("keyB int64, keyA string")) {
		t.Fatal(string(src))
	}
}

func TestGeneratedProduct(t *testing.T) {
	t.Parallel()
	ctx := t.Context()
	path := filepath.Join(t.TempDir(), "test.db")
	db, err := Open(ctx, path)
	if err != nil {
		t.Fatal(err)
	}
	defer testcases.Close(t, db)
	// Exercise the same package selection and framework table exclusions as db:generate.
	cmd := testcases.GoCommand(ctx, "run", "../../cmd/grail", "db:generate", "--check", "--sqlite", path)
	if out, combinedOutputErr := cmd.CombinedOutput(); combinedOutputErr != nil {
		t.Fatalf("%v: %s", combinedOutputErr, out)
	}
	pool := orm.Wrap(db)
	p := inventory.Products
	for _, name := range []string{"Tea", "Mug", "Beans"} {
		if _, createErr := inventory.Products.Create(ctx, pool, p.Name.Set(name), p.InventoryCount.Set(3)); createErr != nil {
			t.Fatal(createErr)
		}
	}
	if n, countErr := p.Where(p.Name.Glob("[MT]*")).Count(ctx, pool); countErr != nil || n != 2 {
		t.Fatal(n, countErr)
	}
	rows, err := p.Where(p.InventoryCount.Gt(0)).Order(p.Name.Asc()).Offset(1).All(ctx, pool)
	if err != nil || len(rows) != 2 || rows[0].Name != "Mug" {
		t.Fatal(rows, err)
	}
	if _, firstErr := p.Limit(0).First(ctx, pool); !errors.Is(firstErr, sql.ErrNoRows) {
		t.Fatal(firstErr)
	}
	if ok, existsErr := p.Offset(3).Exists(ctx, pool); existsErr != nil || ok {
		t.Fatal(ok, existsErr)
	}
	if n, countErr := p.Limit(2).Count(ctx, pool); countErr != nil || n != 2 {
		t.Fatal(n, countErr)
	}
	if _, execErr := db.ExecContext(ctx, "ALTER TABLE products ADD COLUMN details TEXT"); execErr != nil {
		t.Fatal(execErr)
	}
	updated, err := inventory.Products.Touch(ctx, pool, rows[0].ID, 0)
	if err != nil || updated.LockVersion != 1 {
		t.Fatal(updated, err)
	}
}

func TestSQLiteSchemaSnapshot(t *testing.T) {
	t.Parallel()
	ctx := t.Context()
	dir := t.TempDir()

	migratedPath := filepath.Join(dir, "migrated.db")
	migratedDB, err := Open(ctx, migratedPath)
	if err != nil {
		t.Fatal(err)
	}
	defer testcases.Close(t, migratedDB)

	dumpedPath := filepath.Join(dir, "dumped.sql")
	if dumpErr := (migrate.Runner{SQLitePath: migratedPath}).Dump(ctx, dumpedPath); dumpErr != nil {
		t.Fatal(dumpErr)
	}
	output, openErr := os.OpenRoot(dir)
	if openErr != nil {
		t.Fatal(openErr)
	}
	defer testcases.Close(t, output)
	want, err := output.ReadFile("dumped.sql")
	if err != nil {
		t.Fatal(err)
	}
	committed, err := os.ReadFile("db/schema.sql")
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(committed, want) {
		t.Fatal("examples/sqlite/db/schema.sql is stale; run go run ../../cmd/grail db:schema:dump --sqlite")
	}

	restoredPath := filepath.Join(dir, "restored.db")
	restoredRunner := migrate.Runner{SQLitePath: restoredPath, Sources: []fs.FS{migrations}}
	if loadErr := restoredRunner.Load(ctx, "db/schema.sql"); loadErr != nil {
		t.Fatal(loadErr)
	}
	status, err := restoredRunner.Status(ctx)
	if err != nil || len(status) == 0 {
		t.Fatal(status, err)
	}
	for _, s := range status {
		if !s.Applied {
			t.Fatalf("snapshot missed migration %d (%s)", s.Version, s.Path)
		}
	}
	restoredDB, err := sql.Open("sqlite", restoredPath)
	if err != nil {
		t.Fatal(err)
	}
	defer testcases.Close(t, restoredDB)
	migratedTables, err := sqlite.Inspect(ctx, migratedDB)
	if err != nil {
		t.Fatal(err)
	}
	restoredTables, err := sqlite.Inspect(ctx, restoredDB)
	if err != nil {
		t.Fatal(err)
	}
	migratedSrc, err := recordgen.SQLite.Generate("inventory", migratedTables, recordgen.Options{Associations: true})
	if err != nil {
		t.Fatal(err)
	}
	restoredSrc, err := recordgen.SQLite.Generate("inventory", restoredTables, recordgen.Options{Associations: true})
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(migratedSrc, restoredSrc) {
		t.Fatal("snapshot-loaded catalog differs from migrated catalog")
	}
}
