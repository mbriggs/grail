package sqlite_test

import (
	"database/sql"
	"errors"
	"fmt"
	"strings"
	"testing"

	"github.com/mbriggs/grail/record/sqlite"
	catalog "github.com/mbriggs/grail/schema/sqlite"
)

func TestInspectManagedSavepoint(t *testing.T) {
	db, err := sql.Open("sqlite", ":memory:")
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	db.SetMaxOpenConns(1)
	ctx := t.Context()
	_, err = sqlite.Transaction(ctx, db, func(tx *sqlite.Tx) (int, error) {
		var closed *sqlite.Tx
		_, err := sqlite.Savepoint(ctx, tx, func(sp *sqlite.Tx) (int, error) {
			closed = sp
			_, err := sp.ExecContext(ctx, "CREATE TABLE assets(region TEXT,digest BLOB,PRIMARY KEY(region,digest)) WITHOUT ROWID")
			if err != nil {
				return 0, err
			}
			tables, err := catalog.Inspect(ctx, sp)
			if err != nil {
				return 0, err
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
		if err != nil {
			return 0, err
		}
		if _, err := catalog.Inspect(ctx, closed); !errors.Is(err, sql.ErrTxDone) {
			t.Fatal("closed scope", err)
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
				defer db.Close()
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
				if target == "" {
					t.Fatal("missing target")
				}
				_, err = db.ExecContext(ctx, "INSERT INTO items VALUES ('x','b',1,0,0,'incoming') ON CONFLICT "+target+" DO UPDATE SET label=excluded.label")
				var label string
				if scan := db.QueryRowContext(ctx, "SELECT label FROM items").Scan(&label); scan != nil {
					t.Fatal(scan)
				}
				if err == nil || !strings.Contains(err.Error(), "UNIQUE constraint failed") || label != "original" {
					t.Fatalf("target %q left label %q, error %v", target, label, err)
				}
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
