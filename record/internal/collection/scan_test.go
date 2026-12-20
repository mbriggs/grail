package collection_test

import (
	"database/sql"
	"testing"

	"github.com/mbriggs/grail/arel"
	"github.com/mbriggs/grail/record/internal/collection"
	"github.com/mbriggs/grail/record/sqlite"
	_ "modernc.org/sqlite"
)

func TestScanSnapshots(t *testing.T) {
	ctx := t.Context()
	db, err := sql.Open("sqlite", ":memory:")
	if err != nil {
		t.Fatal(err)
	}
	defer func() {
		if closeErr := db.Close(); closeErr != nil {
			t.Error(closeErr)
		}
	}()
	db.SetMaxOpenConns(1)
	if _, err = db.ExecContext(ctx, `CREATE VIEW stock AS
		SELECT 1 AS id, 9 AS quantity UNION ALL SELECT 2, 7 UNION ALL SELECT 3, 'unknown'`); err != nil {
		t.Fatal(err)
	}

	type item struct{ id, quantity int64 }
	var snapshots []*item
	scanned := 0
	stock := sqlite.NewTable(collection.Definition[item]{
		Name: "stock", View: true, Columns: []string{"id", "quantity"},
		Dest: func(row *item) []any {
			scanned++
			return []any{&row.id, &row.quantity}
		},
		Snapshot: func(row *item) { snapshots = append(snapshots, row) },
	})
	items := stock.Collection.Order(arel.Column[*item, int64]("id").Asc())
	// The third row fails conversion after two complete rows.
	rows, err := items.All(ctx, db)
	if err == nil || scanned != 3 || rows != nil || len(snapshots) != 0 {
		t.Fatalf("failed scan returned %v, %d destinations, %d snapshots, error %v", rows, scanned, len(snapshots), err)
	}
	rows, err = items.Limit(2).All(ctx, db)
	if err != nil || len(rows) != 2 || len(snapshots) != 2 {
		t.Fatal(rows, snapshots, err)
	}
	for i, want := range []item{{1, 9}, {2, 7}} {
		if snapshots[i] != &rows[i] || rows[i] != want {
			t.Fatalf("snapshot %d points to %p, row %v at %p", i, snapshots[i], rows[i], &rows[i])
		}
	}
}
