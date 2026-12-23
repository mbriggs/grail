package sqlite_test

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/mbriggs/grail/internal/sqlitefile"
	"github.com/mbriggs/grail/internal/sqlitetest"
	"github.com/mbriggs/grail/internal/testcases"
	"github.com/mbriggs/grail/record/sqlite"
	catalog "github.com/mbriggs/grail/schema/sqlite"
	_ "modernc.org/sqlite"
)

func TestInspectFile(t *testing.T) {
	path := filepath.Join(t.TempDir(), "database #1.sqlite")
	ctx := t.Context()
	if _, err := catalog.InspectFile(ctx, path); err == nil {
		t.Fatal("missing database inspected")
	}
	if _, err := os.Stat(path); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("read-only inspection created the database: %v", err)
	}
	db, err := sqlitefile.Open(path, false)
	if err != nil {
		t.Fatal(err)
	}
	_, err = db.ExecContext(ctx, "CREATE TABLE albums(id INTEGER PRIMARY KEY)")
	testcases.Close(t, db)
	if err != nil {
		t.Fatal(err)
	}
	canceled, cancel := context.WithCancel(ctx)
	cancel()
	if _, cancelErr := catalog.InspectFile(canceled, path); !errors.Is(cancelErr, context.Canceled) {
		t.Fatalf("canceled inspection: %v", cancelErr)
	}
	tables, err := catalog.InspectFile(ctx, path)
	if err != nil || len(tables) != 1 || tables[0].Name != "albums" {
		t.Fatal(tables, err)
	}
	if err := os.Rename(path, path+".after"); err != nil {
		t.Fatal(err)
	}
}

func TestInspectManagedSavepoint(t *testing.T) {
	db, err := sql.Open("sqlite", ":memory:")
	if err != nil {
		t.Fatal(err)
	}
	defer testcases.Close(t, db)
	db.SetMaxOpenConns(1)
	ctx := t.Context()
	_, err = sqlitetest.Transaction(ctx, db, func(tx *sqlite.Tx) (int, error) {
		var closed *sqlite.Tx
		_, transactionErr := sqlitetest.Transaction(ctx, tx, func(sp *sqlite.Tx) (int, error) {
			closed = sp
			_, execErr := sp.ExecContext(ctx, "CREATE TABLE assets(region TEXT,digest BLOB,PRIMARY KEY(region,digest)) WITHOUT ROWID")
			if execErr != nil {
				return 0, execErr
			}
			tables, execErr := catalog.Inspect(ctx, sp)
			if execErr != nil {
				return 0, execErr
			}
			if len(tables) != 1 || !tables[0].WithoutRowID || len(tables[0].Columns) != 2 {
				t.Fatal(tables)
			}
			for _, col := range tables[0].Columns {
				if col.Nullable || col.Identity != "" {
					t.Errorf("invalid WITHOUT ROWID metadata: %+v", col)
				}
			}
			return 0, nil
		})
		if transactionErr != nil {
			return 0, transactionErr
		}
		if _, inspectErr := catalog.Inspect(ctx, closed); !errors.Is(inspectErr, sql.ErrTxDone) {
			t.Fatal("closed scope", inspectErr)
		}
		return 0, nil
	})
	if err != nil {
		t.Fatal(err)
	}
}

// The two indexes differ only by a non-ASCII space in a column name.
// Accidentally selecting the other index can turn an unrelated
// uniqueness violation into an update of the wrong record.
func TestSQLiteConflictIdentity(t *testing.T) {
	for _, r := range "\u00a0\u0085\u2003\u2028\u3000" {
		space := string(r)
		for _, test := range []struct{ name, term, predicate string }{
			{"predicate", "code", space + "flag"},
			{"expression", space + "code || ''", "flag"},
			{"suffix", "code", "flag" + space},
		} {
			t.Run(fmt.Sprintf("%s/%U", test.name, r), func(t *testing.T) {
				db, err := sql.Open("sqlite", ":memory:")
				if err != nil {
					t.Fatal(err)
				}
				defer testcases.Close(t, db)
				db.SetMaxOpenConns(1)
				ctx := t.Context()
				_, err = db.ExecContext(ctx, "CREATE TABLE items(code TEXT, "+space+"code TEXT, flag INTEGER, "+space+"flag INTEGER, flag"+space+" INTEGER, label TEXT);"+
					"CREATE UNIQUE INDEX wanted ON items ("+test.term+") WHERE "+test.predicate+";"+
					"CREATE UNIQUE INDEX other ON items ("+strings.TrimSpace(test.term)+") WHERE flag;"+
					"INSERT INTO items VALUES ('x','a',1,0,0,'original')")
				if err != nil {
					t.Fatal(err)
				}
				tables, err := catalog.Inspect(ctx, db)
				if err != nil {
					t.Fatal(err)
				}
				var target string
				for _, idx := range tables[0].Indexes {
					if idx.Name == "wanted" {
						target = idx.ConflictTarget
					}
				}
				term := `"code" COLLATE "BINARY"`
				if test.name == "expression" {
					term = test.term
				}
				if want := "(" + term + ") WHERE " + test.predicate; target != want {
					t.Fatalf("conflict target %q, want %q", target, want)
				}
				// #nosec G202 -- The conflict target must equal the fixed fixture expression above.
				_, err = db.ExecContext(ctx, "INSERT INTO items VALUES ('x','b',1,0,0,'incoming') ON CONFLICT "+target+" DO UPDATE SET label=excluded.label")
				var label string
				if scan := db.QueryRowContext(ctx, "SELECT label FROM items").Scan(&label); scan != nil {
					t.Fatal(scan)
				}
				if err == nil || !strings.Contains(err.Error(), "UNIQUE constraint failed") || label != "original" {
					t.Fatalf("target %q left label %q, error %v", target, label, err)
				}
				// #nosec G202 -- The same exact fixture target must update the second row.
				if _, err = db.ExecContext(ctx, "INSERT INTO items VALUES ('y','c',1,1,1,'first'), ('y','c',1,1,1,'second') ON CONFLICT "+target+" DO UPDATE SET label=excluded.label"); err != nil {
					t.Fatal(err)
				}
				if err = db.QueryRowContext(ctx, "SELECT label FROM items WHERE code='y'").Scan(&label); err != nil || label != "second" {
					t.Fatal(label, err)
				}
			})
		}
	}
}

func TestCatalogOrder(t *testing.T) {
	db, err := sql.Open("sqlite", ":memory:")
	if err != nil {
		t.Fatal(err)
	}
	defer testcases.Close(t, db)
	db.SetMaxOpenConns(1)
	ctx := t.Context()
	_, err = db.ExecContext(ctx, `
CREATE TABLE parents(a TEXT, b TEXT, PRIMARY KEY(b, a)) WITHOUT ROWID;
CREATE TABLE children(z TEXT, y TEXT, x TEXT,
  FOREIGN KEY(y, z) REFERENCES parents,
  FOREIGN KEY(x, y) REFERENCES parents(a, b));
CREATE UNIQUE INDEX z_key ON children(y COLLATE NOCASE, x COLLATE RTRIM);
CREATE INDEX a_key ON children(z);`)
	if err != nil {
		t.Fatal(err)
	}
	for _, reverse := range []string{"OFF", "ON"} {
		if _, err := db.ExecContext(ctx, "PRAGMA reverse_unordered_selects="+reverse); err != nil {
			t.Fatal(err)
		}
		tables, err := catalog.Inspect(ctx, db)
		if err != nil {
			t.Fatal(err)
		}
		if len(tables) != 2 || tables[0].Name != "children" || !slices.Equal(tables[1].PrimaryKey, []string{"b", "a"}) {
			t.Fatalf("reverse %s: tables %+v", reverse, tables)
		}
		c := tables[0]
		if len(c.Columns) != 3 || c.Columns[0].Name != "z" || c.Columns[1].Name != "y" || c.Columns[2].Name != "x" {
			t.Fatalf("reverse %s: columns %+v", reverse, c.Columns)
		}
		if len(c.Indexes) != 2 || c.Indexes[0].Name != "a_key" || c.Indexes[1].Name != "z_key" ||
			!slices.Equal(c.Indexes[1].Columns, []string{"y", "x"}) || !slices.Equal(c.Indexes[1].Collations, []string{"NOCASE", "RTRIM"}) {
			t.Fatalf("reverse %s: indexes %+v", reverse, c.Indexes)
		}
		want := map[string]string{"y,z": "b,a", "x,y": "a,b"}
		for _, fk := range c.ForeignKeys {
			key := strings.Join(fk.Columns, ",")
			if expected, ok := want[key]; !ok || strings.Join(fk.ReferencedColumns, ",") != expected {
				t.Fatalf("reverse %s: foreign key %+v", reverse, fk)
			}
			delete(want, key)
		}
		if len(want) != 0 {
			t.Fatalf("reverse %s: missing %v", reverse, want)
		}
	}
}
