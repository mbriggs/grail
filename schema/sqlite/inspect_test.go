package sqlite_test

import (
	"database/sql"
	"errors"
	"testing"

	"grail/record/sqlite"
	catalog "grail/schema/sqlite"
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
