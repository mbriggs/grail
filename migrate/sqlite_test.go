package migrate_test

import (
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"testing/fstest"

	"github.com/mbriggs/grail/internal/sqlitefile"
	"github.com/mbriggs/grail/internal/testcases"
	"github.com/mbriggs/grail/migrate"
	"github.com/mbriggs/grail/record/sqlite"
	_ "modernc.org/sqlite"
)

func sqliteRunner(t *testing.T, files fstest.MapFS) migrate.Runner {
	return migrate.Runner{SQLitePath: filepath.Join(t.TempDir(), "data ?#.sqlite"), Environment: "test", Sources: []fs.FS{files}}
}

func sqliteInt(t *testing.T, r migrate.Runner, query string) int {
	t.Helper()
	db, err := sqlitefile.Open(r.SQLitePath, true)
	must(t, err)
	defer testcases.Close(t, db)
	var n int
	must(t, db.QueryRowContext(t.Context(), query).Scan(&n))
	return n
}

func TestCheckedSQLitePath(t *testing.T) {
	t.Chdir(t.TempDir())
	ctx := t.Context()
	const path = "app ?#.sqlite3"
	src := fstest.MapFS{"migrate/1_setup.sql": {Data: []byte("CREATE TABLE items(id INTEGER);")}}
	check := func(want error, detail string) {
		t.Helper()
		got, err := migrate.CheckedSQLitePath(ctx, path, "", src)
		if !errors.Is(err, want) || (err != nil && !strings.Contains(err.Error(), detail)) {
			t.Fatalf("path %q, error %v, want %v with %q", got, err, want, detail)
		}
		if err != nil {
			if got != "" {
				t.Fatal("returned unchecked path", got)
			}
			return
		}
		abs, err := filepath.Abs(path)
		must(t, err)
		if got != abs {
			t.Fatal(got, abs)
		}
	}
	check(fs.ErrNotExist, "db:prepare")
	if _, err := os.Stat(path); !os.IsNotExist(err) {
		t.Fatal("created missing database", err)
	}
	r := migrate.Runner{SQLitePath: path, Sources: []fs.FS{src}}
	must(t, r.Migrate(ctx))
	check(nil, "")
	must(t, os.MkdirAll("db/migrate", 0700))
	must(t, os.WriteFile("db/migrate/1_setup.sql", src["migrate/1_setup.sql"].Data, 0600))
	check(nil, "")
	src["migrate/2_binary.sql"] = &fstest.MapFile{}
	check(migrate.ErrPending, "2_binary.sql")
	delete(src, "migrate/2_binary.sql")
	must(t, os.WriteFile("db/migrate/3_checkout.sql", nil, 0600))
	check(nil, "")
	if _, err := migrate.CheckedSQLitePath(ctx, path, "", nil); err == nil {
		t.Fatal("accepted nil migration source")
	}
}

func TestSQLiteHistory(t *testing.T) {
	t.Parallel()
	ctx := t.Context()
	files := fstest.MapFS{
		"1_base.sql": sql(`CREATE TABLE items(id INTEGER PRIMARY KEY, title TEXT) STRICT;
 CREATE TRIGGER fill AFTER INSERT ON items BEGIN
 UPDATE items SET title=';COMMIT; --' WHERE id=NEW.id;
 END;
 ---- create above / drop below ----
 DROP TABLE items;`),
		"3_index.search.sql": sql("CREATE UNIQUE INDEX titles ON items(title) WHERE title IS NOT NULL;\n---- create above / drop below ----\nDROP INDEX titles;"),
	}
	r := sqliteRunner(t, files)
	if _, err := r.Status(ctx); err == nil {
		t.Fatal("read created missing file")
	}
	if _, err := os.Stat(r.SQLitePath); !os.IsNotExist(err) {
		t.Fatal(err)
	}
	must(t, r.Forward(ctx, 1))
	if err := r.Check(ctx); !errors.Is(err, migrate.ErrPending) {
		t.Fatal(err)
	}
	must(t, r.Up(ctx, 3))
	files["2_extra.sql"] = sql("ALTER TABLE items ADD COLUMN extra BLOB;\n---- create above / drop below ----\nALTER TABLE items DROP COLUMN extra;")
	must(t, r.Migrate(ctx))
	must(t, r.Check(ctx))
	must(t, r.RedoVersion(ctx, 2))
	scoped := r
	scoped.Scope = "search"
	must(t, scoped.Rollback(ctx, 1))
	must(t, r.Redo(ctx, 1))
	must(t, r.Seed(ctx, "INSERT INTO items DEFAULT VALUES"))
	if sqliteInt(t, r, "SELECT count(*) FROM items WHERE title=';COMMIT; --'") != 1 {
		t.Fatal("trigger lost")
	}
	path := filepath.Join(t.TempDir(), "schema.sql")
	must(t, r.Dump(ctx, path))
	if err := r.Dump(ctx, r.SQLitePath); err == nil {
		t.Fatal("snapshot overwrote database")
	}
	copy := sqliteRunner(t, files)
	copy.Environment = "new"
	must(t, copy.Load(ctx, path))
	must(t, copy.Check(ctx))
	first, err := fs.ReadFile(os.DirFS(filepath.Dir(path)), filepath.Base(path))
	must(t, err)
	must(t, copy.Dump(ctx, path))
	second, err := fs.ReadFile(os.DirFS(filepath.Dir(path)), filepath.Base(path))
	must(t, err)
	if string(first) != string(second) {
		t.Fatalf("dump changed after reload\n%s\n%s", first, second)
	}
	if sqliteInt(t, copy, "SELECT count(*) FROM items") != 0 {
		t.Fatal("dump included application rows")
	}
	must(t, copy.Seed(ctx, "INSERT INTO items DEFAULT VALUES"))
	if sqliteInt(t, copy, "SELECT count(*) FROM items WHERE title IS NOT NULL") != 1 {
		t.Fatal("missing trigger after load")
	}
	if err := copy.Load(ctx, path); err == nil {
		t.Fatal("loaded occupied file")
	}
	must(t, r.To(ctx, 0))
	if sqliteInt(t, r, "SELECT count(*) FROM schema_migrations") != 0 {
		t.Fatal("versions after rollback")
	}
	r.Environment = "other"
	if err := r.Migrate(ctx); err == nil || !strings.Contains(err.Error(), "environment") {
		t.Fatal(err)
	}
}

func TestSQLiteAtomicityAndLocking(t *testing.T) {
	t.Parallel()
	ctx := t.Context()
	files := fstest.MapFS{"1_good.sql": sql("CREATE TABLE good(id INTEGER PRIMARY KEY)"), "2_bad.sql": sql("CREATE TABLE bad(id); INSERT INTO missing VALUES (1);")}
	r := sqliteRunner(t, files)
	if err := r.Migrate(ctx); err == nil {
		t.Fatal("accepted broken migration")
	}
	if sqliteInt(t, r, "SELECT count(*) FROM sqlite_schema WHERE name='bad'") != 0 || sqliteInt(t, r, "SELECT count(*) FROM schema_migrations") != 1 {
		t.Fatal("wrong transaction boundary")
	}
	db, err := sqlitefile.Open(r.SQLitePath, false)
	must(t, err)
	defer testcases.Close(t, db)
	conn, err := db.Conn(ctx)
	must(t, err)
	defer testcases.Close(t, conn)
	_, err = conn.ExecContext(ctx, "BEGIN IMMEDIATE")
	must(t, err)
	if migrateErr := r.Migrate(ctx); !errors.Is(migrateErr, migrate.ErrLocked) {
		t.Fatalf("lock: %v", migrateErr)
	}
	_, err = conn.ExecContext(ctx, "ROLLBACK")
	must(t, err)
	for _, body := range []string{"-- only\n/* comment */;", "CREATE TABLE bad(id); /* escape */ COMMIT;", "CREATE TABLE bad(id); END TRANSACTION;"} {
		files["2_bad.sql"] = sql(body)
		if err := r.Migrate(ctx); err == nil {
			t.Fatal(body)
		}
	}
	files["2_bad.sql"] = sql("---- tern: disable-tx ----\nVACUUM;\n---- create above / drop below ----\n/* irreversible */")
	must(t, r.Migrate(ctx))
	if err := r.Down(ctx, 2); !errors.Is(err, migrate.ErrIrreversible) {
		t.Fatal(err)
	}
}

func TestSQLiteRebuild(t *testing.T) {
	t.Parallel()
	ctx := t.Context()
	files := fstest.MapFS{"1_base.sql": sql(`CREATE TABLE parents(id INTEGER PRIMARY KEY);
 CREATE TABLE children(parent_id INTEGER REFERENCES parents(id) ON DELETE CASCADE);
 INSERT INTO parents VALUES(1); INSERT INTO children VALUES(1);`)}
	r := sqliteRunner(t, files)
	must(t, r.Migrate(ctx))
	rebuild := `---- grail: sqlite-rebuild ----
 CREATE TABLE replacement(id INTEGER PRIMARY KEY, label TEXT NOT NULL) STRICT;
 INSERT INTO replacement SELECT id,'original' FROM parents;
 DROP TABLE parents;
 ALTER TABLE replacement RENAME TO parents;`
	files["2_rebuild.sql"] = sql(rebuild + " DELETE FROM parents;")
	if err := r.Migrate(ctx); err == nil || !strings.Contains(err.Error(), "foreign key check") {
		t.Fatal(err)
	}
	if sqliteInt(t, r, "SELECT count(*) FROM parents") != 1 {
		t.Fatal("failed rebuild committed")
	}
	files["2_rebuild.sql"] = sql(rebuild)
	must(t, r.Migrate(ctx))
	if sqliteInt(t, r, "SELECT count(*) FROM children") != 1 {
		t.Fatal("cascade lost children")
	}
	files["3_bad.sql"] = sql("INSERT INTO children VALUES(2)")
	if err := r.Migrate(ctx); err == nil {
		t.Fatal("foreign keys left disabled")
	}
}

// SQLite ignores the pragma in a transaction, so this rebuild would delete the children.
func TestSQLiteRebuildNeedsMarker(t *testing.T) {
	t.Parallel()
	ctx := t.Context()
	const rebuild = `CREATE TABLE replacement(id INTEGER PRIMARY KEY) STRICT;
 INSERT INTO replacement SELECT id FROM parents;
 DROP TABLE parents;
 ALTER TABLE replacement RENAME TO parents;`
	for _, pragma := range []string{
		"PRAGMA foreign_keys=OFF;", "pragma main.foreign_keys = 0;", "PRAGMA foreign_keys(no);",
		`/* rebuild */ PRAGMA "foreign_keys" = 'false';`, "SELECT 1; PRAGMA foreign_keys=off;",
	} {
		files := fstest.MapFS{"1_base.sql": sql(`CREATE TABLE parents(id INTEGER PRIMARY KEY);
 CREATE TABLE children(parent_id INTEGER REFERENCES parents(id) ON DELETE CASCADE);
 INSERT INTO parents VALUES(1); INSERT INTO children VALUES(1);`)}
		r := sqliteRunner(t, files)
		must(t, r.Migrate(ctx))
		files["2_rebuild.sql"] = sql(pragma + rebuild + "PRAGMA foreign_keys=ON;")
		if err := r.Migrate(ctx); err == nil || !strings.Contains(err.Error(), "grail: sqlite-rebuild") {
			t.Errorf("%s: %v", pragma, err)
		}
		if n := sqliteInt(t, r, "SELECT count(*) FROM children"); n != 1 {
			t.Errorf("%s: %d children left", pragma, n)
		}
		files["2_rebuild.sql"] = sql("---- grail: sqlite-rebuild ----\n" + pragma + rebuild)
		must(t, r.Migrate(ctx))
		if n := sqliteInt(t, r, "SELECT count(*) FROM children"); n != 1 {
			t.Errorf("%s with the marker: %d children left", pragma, n)
		}
	}
	for _, replace := range []string{rebuild,
		`CREATE TABLE copy AS SELECT * FROM parents; DROP TABLE parents; CREATE TABLE Parents(id INTEGER PRIMARY KEY);
 INSERT INTO parents SELECT id FROM copy; DROP TABLE copy;`,
		`ALTER TABLE main."parents" RENAME TO [old]; CREATE TABLE parents(id INTEGER PRIMARY KEY);
 INSERT INTO parents SELECT id FROM old; DROP TABLE IF EXISTS main.old;`} {
		for _, action := range []string{"CASCADE", "SET NULL"} {
			files := fstest.MapFS{"1_base.sql": sql(`CREATE TABLE parents(id INTEGER PRIMARY KEY);
 CREATE TABLE children(parent_id INTEGER REFERENCES Parents(id) ON DELETE ` + action + `);
 INSERT INTO parents VALUES(1); INSERT INTO children VALUES(1);`)}
			r := sqliteRunner(t, files)
			must(t, r.Migrate(ctx))
			files["2_rebuild.sql"] = sql(replace)
			if err := r.Migrate(ctx); err == nil || !strings.Contains(err.Error(), "rows in children") {
				t.Errorf("%s with %s: %v", replace, action, err)
			}
			if n := sqliteInt(t, r, "SELECT count(parent_id) FROM children"); n != 1 {
				t.Errorf("%s with %s: %d references left", replace, action, n)
			}
		}
	}
	tree := fstest.MapFS{"1_base.sql": sql(`CREATE TABLE nodes(id INTEGER PRIMARY KEY, parent_id INTEGER REFERENCES nodes(id) ON DELETE CASCADE);
 INSERT INTO nodes VALUES(1,NULL),(2,1);`)}
	r := sqliteRunner(t, tree)
	must(t, r.Migrate(ctx))
	const replaceTree = `CREATE TABLE replacement(id INTEGER PRIMARY KEY, parent_id INTEGER REFERENCES nodes(id) ON DELETE CASCADE);
 INSERT INTO replacement SELECT * FROM nodes; DROP TABLE nodes; ALTER TABLE replacement RENAME TO nodes;`
	tree["2_rebuild.sql"] = sql(replaceTree)
	if err := r.Migrate(ctx); err == nil || !strings.Contains(err.Error(), "rows in nodes") {
		t.Errorf("a tree: %v", err)
	}
	tree["2_rebuild.sql"] = sql("---- grail: sqlite-rebuild ----\n" + replaceTree)
	must(t, r.Migrate(ctx))
	if n := sqliteInt(t, r, "SELECT count(*) FROM nodes"); n != 2 {
		t.Errorf("%d nodes left", n)
	}
	const awkward = `"l'""école"`
	quoted := fstest.MapFS{"1_base.sql": sql("CREATE TABLE " + awkward + "(id INTEGER PRIMARY KEY); CREATE TABLE children(parent_id INTEGER REFERENCES " + awkward + " ON DELETE CASCADE)")}
	r = sqliteRunner(t, quoted)
	must(t, r.Migrate(ctx))
	quoted["2_rebuild.sql"] = sql("DROP TABLE " + awkward + "; CREATE TABLE " + awkward + "(id INTEGER PRIMARY KEY)")
	if err := r.Migrate(ctx); err == nil || !strings.Contains(err.Error(), "rows in children") {
		t.Errorf("a quoted name: %v", err)
	}
	renamed := fstest.MapFS{"1_base.sql": sql(`CREATE TABLE parents(id INTEGER PRIMARY KEY);
 CREATE TABLE children(parent_id INTEGER REFERENCES parents(id) ON DELETE CASCADE)`)}
	r = sqliteRunner(t, renamed)
	must(t, r.Migrate(ctx))
	renamed["2_rebuild.sql"] = sql(`---- grail: sqlite-rebuild ----
 ALTER TABLE parents RENAME TO older; ALTER TABLE older RENAME TO oldest; CREATE TABLE parents(id INTEGER PRIMARY KEY); DROP TABLE oldest`)
	if err := r.Migrate(ctx); err == nil || !strings.Contains(err.Error(), "children refers to oldest") {
		t.Errorf("a renamed table with the marker: %v", err)
	}
	renamed["2_rebuild.sql"] = sql(strings.TrimPrefix(string(renamed["2_rebuild.sql"].Data), "---- grail: sqlite-rebuild ----"))
	if err := r.Migrate(ctx); err == nil || !strings.Contains(err.Error(), "rows in children") {
		t.Errorf("a renamed table: %v", err)
	}
	moved := fstest.MapFS{"1_base.sql": sql(`CREATE TABLE parents(id INTEGER PRIMARY KEY);
 CREATE TABLE children(parent_id INTEGER REFERENCES parents(id) ON DELETE CASCADE);
 INSERT INTO parents VALUES(1); INSERT INTO children VALUES(1);`)}
	r = sqliteRunner(t, moved)
	must(t, r.Migrate(ctx))
	moved["2_rebuild.sql"] = sql("ALTER TABLE children RENAME TO moved;" + rebuild)
	if err := r.Migrate(ctx); err == nil || !strings.Contains(err.Error(), "rows in children") {
		t.Errorf("renamed children: %v", err)
	}
	moved["2_rebuild.sql"] = sql("ALTER TABLE children RENAME TO moved; DROP TABLE moved;" + rebuild)
	must(t, r.Migrate(ctx))
	const plain = `CREATE TABLE parents(id INTEGER PRIMARY KEY); CREATE TABLE children(parent_id INTEGER REFERENCES parents(id));`
	broken := sqliteRunner(t, fstest.MapFS{"1_base.sql": sql(plain), "2_rebuild.sql": sql("ALTER TABLE parents RENAME TO old; CREATE TABLE parents(id INTEGER PRIMARY KEY); DROP TABLE old")})
	if err := broken.Migrate(ctx); err == nil || !strings.Contains(err.Error(), "children refers to old") {
		t.Errorf("a renamed table without the marker: %v", err)
	}
	bracket := sqliteRunner(t, fstest.MapFS{"1_base.sql": sql("CREATE TABLE [[parents](id INTEGER PRIMARY KEY); CREATE TABLE children(parent_id INTEGER REFERENCES [[parents](id) ON DELETE CASCADE)"),
		"2_rebuild.sql": sql("DROP TABLE [[parents]; CREATE TABLE [[parents](id INTEGER PRIMARY KEY)")})
	if err := bracket.Migrate(ctx); err == nil || !strings.Contains(err.Error(), "rows in children") {
		t.Errorf("a bracketed name: %v", err)
	}
	const family = `CREATE TABLE parents(id INTEGER PRIMARY KEY); CREATE TABLE children(parent_id INTEGER REFERENCES parents(id) ON DELETE CASCADE);
 INSERT INTO parents VALUES(1); INSERT INTO children VALUES(1);`
	const saved = "CREATE TABLE saved AS SELECT * FROM children;"
	const recreate = "CREATE TABLE children(parent_id INTEGER REFERENCES parents(id) ON DELETE CASCADE); INSERT INTO children SELECT * FROM saved;"
	const rebuildAfter = "CREATE TABLE parents(id INTEGER PRIMARY KEY); INSERT INTO parents VALUES(1);"
	for script, safe := range map[string]bool{
		// The parents move to the name that their replacement gets.
		"ALTER TABLE parents RENAME TO customers;" + strings.ReplaceAll(rebuild, "parents", "customers"): false,
		// Both tables are replaced. Only children that exist by then go with the parents.
		saved + "DROP TABLE children;" + rebuild + recreate: true,
		saved + "DROP TABLE children;" + recreate + rebuild: false,
		// The children are copied after they lost their rows.
		"DROP TABLE parents;" + saved + "DROP TABLE children;" + rebuildAfter + recreate: false,
		// SQLite takes the first change back.
		"SAVEPOINT draft; ALTER TABLE parents RENAME TO old; ROLLBACK TO draft; RELEASE draft;" + rebuild: false,
		"SAVEPOINT draft; DROP TABLE children; ROLLBACK TO draft; RELEASE draft;" + rebuild:               false,
		// Neither the parents nor the children have a name that they had before.
		rebuild + "ALTER TABLE parents RENAME TO customers;": false,
	} {
		family := fstest.MapFS{"1_base.sql": sql(family)}
		both := sqliteRunner(t, family)
		must(t, both.Migrate(ctx))
		family["2_rebuild.sql"] = sql(script)
		if err := both.Migrate(ctx); (err == nil) != safe || !safe && !strings.Contains(err.Error(), "rows in children") {
			t.Errorf("%s: %v", script, err)
		}
		if n := sqliteInt(t, both, "SELECT count(*) FROM children"); n != 1 {
			t.Errorf("%s: %d children left", script, n)
		}
	}
	const rebuildItems = `CREATE TABLE new_items(parent_id INTEGER REFERENCES parents(id) ON DELETE CASCADE);
 INSERT INTO new_items SELECT parent_id FROM children; DROP TABLE children; ALTER TABLE new_items RENAME TO items;`
	items := fstest.MapFS{"1_base.sql": sql(family), "2_rebuild.sql": sql(rebuildItems + rebuild)}
	if err := sqliteRunner(t, items).Migrate(ctx); err == nil || !strings.Contains(err.Error(), "rows in children") {
		t.Errorf("rebuilt children with a new name: %v", err)
	}
	must(t, sqliteRunner(t, fstest.MapFS{"1_base.sql": tree["1_base.sql"], "2_drop.sql": sql("DROP TABLE nodes")}).Migrate(ctx))
	// Dropping both is fine in either order.
	for _, script := range []string{"DROP TABLE parents; DROP TABLE children", "DROP TABLE children; DROP TABLE parents"} {
		must(t, sqliteRunner(t, fstest.MapFS{"1_base.sql": sql(family), "2_drop.sql": sql(script)}).Migrate(ctx))
	}
	// A name used twice is two tables. The one that others refer to stays.
	must(t, sqliteRunner(t, fstest.MapFS{"1_base.sql": sql(`CREATE TABLE legacy(id INTEGER PRIMARY KEY); CREATE TABLE parents(id INTEGER PRIMARY KEY);
 CREATE TABLE children(parent_id INTEGER REFERENCES parents(id) ON DELETE CASCADE)`),
		"2_swap.sql": sql("ALTER TABLE legacy RENAME TO dead; ALTER TABLE parents RENAME TO legacy; DROP TABLE IF EXISTS dead; CREATE TABLE IF NOT EXISTS parents(id INTEGER PRIMARY KEY)")}).Migrate(ctx))
	// Only the unreferenced table goes, and the references follow the other to its name.
	must(t, sqliteRunner(t, fstest.MapFS{"1_base.sql": sql(`CREATE TABLE legacy(id INTEGER PRIMARY KEY); CREATE TABLE parents(id INTEGER PRIMARY KEY);
 CREATE TABLE children(parent_id INTEGER REFERENCES parents(id) ON DELETE CASCADE)`), "2_swap.sql": sql("DROP TABLE legacy; ALTER TABLE parents RENAME TO legacy")}).Migrate(ctx))
	// The children go first here, so the parents take nothing with them.
	must(t, sqliteRunner(t, fstest.MapFS{"1_base.sql": sql(`CREATE TABLE parents(id INTEGER PRIMARY KEY);
 CREATE TABLE children(parent_id INTEGER REFERENCES parents(id) ON DELETE CASCADE)`), "2_rebuild.sql": sql("DROP TABLE children;" + rebuild)}).Migrate(ctx))
	forest := fstest.MapFS{"1_base.sql": tree["1_base.sql"], "2_rebuild.sql": sql("ALTER TABLE nodes RENAME TO items;" + strings.ReplaceAll(replaceTree, "nodes", "items"))}
	if err := sqliteRunner(t, forest).Migrate(ctx); err == nil || !strings.Contains(err.Error(), "rows in nodes") {
		t.Errorf("a renamed tree: %v", err)
	}
	// Nothing refers to the first table, and the second is only dropped.
	harmless := sqliteRunner(t, fstest.MapFS{"1_base.sql": sql("CREATE TABLE parents(id INTEGER PRIMARY KEY); INSERT INTO parents VALUES(1);"), "2_rebuild.sql": sql(rebuild),
		"3_children.sql": sql("CREATE TABLE children(parent_id INTEGER REFERENCES parents(id) ON DELETE CASCADE)"), "4_drop.sql": sql("DROP TABLE children; DROP TABLE parents")})
	must(t, harmless.Migrate(ctx))
	r = sqliteRunner(t, fstest.MapFS{"1_base.sql": sql("PRAGMA foreign_keys=ON; PRAGMA foreign_keys; PRAGMA defer_foreign_keys=OFF; CREATE TABLE t(note TEXT DEFAULT 'PRAGMA foreign_keys=OFF')")})
	must(t, r.Migrate(ctx))
}

func TestSQLiteSnapshotMissingSource(t *testing.T) {
	t.Parallel()
	r := sqliteRunner(t, nil)
	path := filepath.Join(t.TempDir(), "schema.sql")
	must(t, os.WriteFile(path, []byte("keep"), 0600))
	if err := r.Dump(t.Context(), path); err == nil {
		t.Fatal("dumped missing source")
	}
	if _, err := os.Stat(r.SQLitePath); !os.IsNotExist(err) {
		t.Fatal("created SQLite file")
	}
	data, err := fs.ReadFile(os.DirFS(filepath.Dir(path)), filepath.Base(path))
	must(t, err)
	if string(data) != "keep" {
		t.Fatal("overwrote snapshot")
	}
}

func TestCopiedSQLiteRebuild(t *testing.T) {
	t.Parallel()
	ctx := t.Context()
	dir := t.TempDir()
	must(t, os.WriteFile(filepath.Join(dir, "1_base.sql"), []byte(`CREATE TABLE parents(id INTEGER PRIMARY KEY);
 CREATE TABLE children(parent_id INTEGER REFERENCES parents(id) ON DELETE CASCADE);
 INSERT INTO parents VALUES(1); INSERT INTO children VALUES(1);
 ---- create above / drop below ----
 DROP TABLE children; DROP TABLE parents;`), 0600))
	rebuild := `---- grail: sqlite-rebuild ----
 CREATE TABLE replacement(id INTEGER PRIMARY KEY);
 INSERT INTO replacement SELECT id FROM parents;
 DROP TABLE parents;
 ALTER TABLE replacement RENAME TO parents;`
	source := fstest.MapFS{"1_rebuild.sql": sql(rebuild + "\n---- create above / drop below ----\n-- inverse\n" + rebuild)}
	_, err := migrate.Copy(dir, "catalog", source)
	must(t, err)
	r := sqliteRunner(t, nil)
	r.Sources = []fs.FS{os.DirFS(dir)}
	must(t, r.Migrate(ctx))
	checkChildren := func() {
		t.Helper()
		if sqliteInt(t, r, "SELECT count(*) FROM children WHERE parent_id=1") != 1 {
			t.Fatal("rebuilding a parent deleted its child")
		}
	}
	checkChildren()
	files, err := r.Status(ctx)
	must(t, err)
	v := files[1].Version
	if _, revertErr := migrate.Revert(dir, 1, v); revertErr == nil {
		t.Fatal("combined a rebuild with unrelated SQL")
	}
	_, err = migrate.Revert(dir, v)
	must(t, err)
	must(t, r.Migrate(ctx))
	checkChildren()
	must(t, r.Rollback(ctx, 1))
	checkChildren()
}

func TestSQLiteMigrationSavepoints(t *testing.T) {
	t.Parallel()
	ctx := t.Context()
	files := fstest.MapFS{"1_base.sql": sql("CREATE TABLE items(id INTEGER PRIMARY KEY)")}
	r := sqliteRunner(t, files)
	must(t, r.Migrate(ctx))
	files["2_bad.sql"] = sql("---- tern: disable-tx ----\nSAVEPOINT draft; RELEASE draft")
	if err := r.Migrate(ctx); err == nil {
		t.Fatal("accepted a transaction outside runner control")
	}
	delete(files, "2_bad.sql")
	const prefix = "INSERT INTO items VALUES(1); SAVEPOINT draft; INSERT INTO items VALUES(2); "
	const suffix = "; RELEASE draft; INSERT INTO items VALUES(3);"
	for _, rollback := range []string{
		"ROLLBACK TO draft",
		"rollback /* note */ to savepoint draft",
		"ROLLBACK TRANSACTION -- note\n TO draft",
		"ROLLBACK TRANSACTION [work] TO SAVEPOINT draft",
		"ROLLBACK TRANSACTION école TO draft",
	} {
		files["2_items.sql"] = sql(prefix + rollback + suffix + split + "DELETE FROM items")
		must(t, r.Migrate(ctx))
		if got := sqliteInt(t, r, "SELECT sum(1 << id) FROM items"); got != 10 {
			t.Fatalf("%s: item mask %d, want ids 1 and 3", rollback, got)
		}
		must(t, r.Down(ctx, 2))
	}
	files["2_items.sql"] = sql(prefix + "ROLLBACK TO draft" + suffix + " INSERT INTO items VALUES(3)")
	if err := r.Migrate(ctx); err == nil || !strings.Contains(err.Error(), "UNIQUE") {
		t.Fatalf("wanted constraint failure after release, got %v", err)
	}
	if sqliteInt(t, r, "SELECT count(*) FROM items") != 0 || sqliteInt(t, r, "SELECT count(*) FROM schema_migrations") != 1 {
		t.Fatal("released savepoint survived outer rollback")
	}
}

func TestSQLiteRejectOuterRollback(t *testing.T) {
	t.Parallel()
	ctx := t.Context()
	files := fstest.MapFS{"1_base.sql": sql("CREATE TABLE items(id INTEGER PRIMARY KEY)")}
	r := sqliteRunner(t, files)
	must(t, r.Migrate(ctx))
	for _, stmt := range []string{
		"ROLLBACK", "ROLLBACK TRANSACTION", "ROLLBACK TRANSACTION [TO]",
		"ROLLBACK TRANSACTION 'TO'", "ROLLBACK /* TO draft */", "ROLLBACK -- TO draft\n",
		"ROLLBACK TRANSACTION éTO", "ROLLBACK TRANSACTION work", "ROLLBACK TRANSACTION work; -- TO\n",
		"SAVEPOINT draft; ROLLBACK TO draft; RELEASE draft; ROLLBACK",
	} {
		files["2_bad.sql"] = sql(stmt + "; INSERT INTO items VALUES(1)")
		if err := r.Migrate(ctx); err == nil || !strings.Contains(err.Error(), "runner transaction") {
			t.Fatalf("preflight for %q returned %v", stmt, err)
		}
		if sqliteInt(t, r, "SELECT count(*) FROM items") != 0 {
			t.Fatalf("%q escaped the runner transaction", stmt)
		}
	}
}

func TestSQLiteReadOnlyPlanning(t *testing.T) {
	t.Parallel()
	ctx := t.Context()
	files := fstest.MapFS{"1_base.sql": sql("CREATE TABLE items(id INTEGER PRIMARY KEY)")}
	r := sqliteRunner(t, files)
	must(t, r.Migrate(ctx))
	db, err := sqlitefile.Open(r.SQLitePath, false)
	must(t, err)
	defer testcases.Close(t, db)
	conn, err := db.Conn(ctx)
	must(t, err)
	defer testcases.Close(t, conn)
	for _, journal := range []string{"DELETE", "WAL"} {
		var mode string
		must(t, conn.QueryRowContext(ctx, "PRAGMA journal_mode="+journal).Scan(&mode))
		if !strings.EqualFold(mode, journal) {
			t.Fatal(mode)
		}
		_, err := conn.ExecContext(ctx, "BEGIN IMMEDIATE; INSERT INTO items VALUES(1)")
		must(t, err)
		must(t, r.Migrate(ctx))
		other := r
		other.Environment = "other"
		if migrateErr := other.Migrate(ctx); migrateErr == nil || !strings.Contains(migrateErr.Error(), "environment") {
			t.Fatalf("empty plan missed environment mismatch: %v", migrateErr)
		}
		files["2_pending.sql"] = sql("ALTER TABLE items ADD COLUMN label TEXT")
		if migrateErr := r.Migrate(ctx); !errors.Is(migrateErr, migrate.ErrLocked) {
			t.Fatalf("pending migration with concurrent writer: %v", migrateErr)
		}
		delete(files, "2_pending.sql")
		_, err = conn.ExecContext(ctx, "ROLLBACK")
		must(t, err)
	}
}

type changingSource struct {
	fstest.MapFS
	beforeRead func()
}

func (s changingSource) ReadFile(path string) ([]byte, error) {
	s.beforeRead()
	return s.MapFS.ReadFile(path)
}

func TestSQLiteChangedPlan(t *testing.T) {
	t.Parallel()
	ctx := t.Context()
	files := fstest.MapFS{
		"1_first.app.sql":     sql("CREATE TABLE first(id int)"),
		"2_unrelated.pkg.sql": sql("CREATE TABLE unrelated(id int)"),
	}
	r := sqliteRunner(t, files)
	must(t, r.Initialize(ctx))
	app := r
	app.Scope = "app"
	// Commit a different scope's migration between reading history and
	// executing the first step. No scheduling or sleeps are required.
	app.Sources = []fs.FS{changingSource{files, func() { must(t, r.Up(ctx, 2)) }}}
	if err := app.Migrate(ctx); !errors.Is(err, migrate.ErrLocked) {
		t.Fatalf("accepted stale plan: %v", err)
	}
	if sqliteInt(t, r, "SELECT count(*) FROM sqlite_schema WHERE name='first'") != 0 ||
		sqliteInt(t, r, "SELECT version FROM schema_migrations") != 2 {
		t.Fatal("unexpected schema or migration history")
	}
	must(t, r.Migrate(ctx))
	must(t, r.Check(ctx))
}

func TestSQLiteTextVersion(t *testing.T) {
	ctx := t.Context()
	r := sqliteRunner(t, fstest.MapFS{"001_items.sql": sql("CREATE TABLE items(id integer)" + split + "DROP TABLE items")})
	db, err := sqlitefile.Open(r.SQLitePath, false)
	must(t, err)
	_, err = db.ExecContext(ctx, `CREATE TABLE schema_migrations(version varchar NOT NULL PRIMARY KEY);
INSERT INTO schema_migrations VALUES('001');
CREATE TABLE items(id integer);`)
	must(t, err)
	must(t, db.Close())
	must(t, r.Check(ctx))
	must(t, r.Down(ctx, 1))
	if sqliteInt(t, r, "SELECT count(*) FROM schema_migrations") != 0 {
		t.Fatal("left version behind")
	}
	must(t, r.Migrate(ctx))
	must(t, r.Check(ctx))
}

func TestSQLiteRestoreBookkeeping(t *testing.T) {
	t.Parallel()
	r := sqliteRunner(t, nil)
	path := t.TempDir() + "/schema.sql"
	for _, script := range []string{
		"CREATE TABLE grail_metadata(key TEXT PRIMARY KEY,value TEXT NOT NULL); INSERT INTO grail_metadata VALUES('environment','production')",
		"CREATE TABLE schema_migrations(version INTEGER PRIMARY KEY); INSERT INTO schema_migrations VALUES(0)",
		"CREATE TABLE grail_metadata(key TEXT PRIMARY KEY,value TEXT NOT NULL); CREATE TRIGGER stop BEFORE INSERT ON grail_metadata BEGIN SELECT RAISE(ABORT,'interrupted'); END;",
	} {
		must(t, os.WriteFile(path, []byte("CREATE TABLE loaded(id int);"+script), 0600))
		if err := r.Load(t.Context(), path); err == nil {
			t.Fatalf("accepted %s", script)
		}
		if n := sqliteInt(t, r, "SELECT count(*) FROM sqlite_schema WHERE name IN ('loaded','grail_metadata','schema_migrations')"); n != 0 {
			t.Fatal("partial restore", n)
		}
	}
	must(t, os.WriteFile(path, []byte("-- awaiting first migration\n"), 0600))
	must(t, r.Load(t.Context(), path))
	must(t, r.Check(t.Context()))
}

func TestSQLiteTargetGap(t *testing.T) {
	t.Parallel()
	checkTargetGap(t, sqliteRunner(t, nil))
}

func TestSQLiteCopiedMigrationHeaders(t *testing.T) {
	t.Parallel()
	checkCopiedMigrationHeaders(t, sqliteRunner(t, nil))
}

func TestSQLiteMigrationProgress(t *testing.T) {
	t.Parallel()
	checkMigrationProgress(t, sqliteRunner(t, nil))
}

func TestExplicitSQLiteEnvironment(t *testing.T) {
	t.Chdir(t.TempDir())
	t.Setenv("GRAIL_ENV", "../ambient")
	ctx := t.Context()
	src := fstest.MapFS{"1_setup.sql": sql("CREATE TABLE items(id INTEGER)")}
	must(t, os.Mkdir("db", 0700))
	file := filepath.Join("db", "staging.sqlite3")
	r := migrate.Runner{SQLitePath: file, Sources: []fs.FS{src}}
	must(t, r.Migrate(ctx))
	got, err := migrate.CheckedSQLitePath(ctx, "", "staging", src)
	must(t, err)
	want, err := filepath.Abs(file)
	must(t, err)
	if got != want {
		t.Fatalf("opened %q, expected %q", got, want)
	}
	if _, err := migrate.CheckedSQLitePath(ctx, "", "../unsafe", src); err == nil {
		t.Fatal("accepted invalid environment")
	}
}

func TestCheckSQLite(t *testing.T) {
	ctx := t.Context()
	src := fstest.MapFS{"1_setup.sql": sql("CREATE TABLE items(id INTEGER)")}
	r := sqliteRunner(t, src)
	must(t, r.Migrate(ctx))
	db, err := sqlitefile.Open(r.SQLitePath, true)
	must(t, err)
	defer testcases.Close(t, db)
	handle := sqlite.Wrap(db)
	must(t, migrate.Check(ctx, handle, src))
	src["2_new.sql"] = sql("CREATE TABLE orders(id INTEGER)")
	if err := migrate.Check(ctx, handle, src); !errors.Is(err, migrate.ErrPending) || !strings.Contains(err.Error(), "2_new.sql") {
		t.Fatal(err)
	}
}

// A server or worker once opened another environment's database without a word.
func TestCheckEnvironment(t *testing.T) {
	ctx := t.Context()
	src := fstest.MapFS{"1_setup.sql": sql("CREATE TABLE items(id INTEGER)")}
	for _, tc := range []struct{ label, env, want string }{
		{"production", "production", ""}, {"development", "", ""}, {"", "production", ""},
		{"production", "", `environment "production"`}, {"production", "staging", `means "staging"`},
		{"production", "prod", "unknown GRAIL_ENV"},
	} {
		file := filepath.Join(t.TempDir(), "app.sqlite3")
		must(t, (migrate.Runner{SQLitePath: file, Environment: tc.label, Sources: []fs.FS{src}}).Migrate(ctx))
		_, pathErr := migrate.CheckedSQLitePath(ctx, file, tc.env, src)
		db, err := sqlite.OpenPool(ctx, file)
		must(t, err)
		handleErr := migrate.CheckEnvironment(ctx, sqlite.Wrap(db), tc.env)
		must(t, db.Close())
		for _, err := range []error{pathErr, handleErr} {
			if (err == nil) != (tc.want == "") || err != nil && !strings.Contains(err.Error(), tc.want) {
				t.Errorf("%+v: %v", tc, err)
			}
		}
	}
}
