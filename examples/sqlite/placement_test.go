package sqlite

import (
	"context"
	"errors"
	"testing"

	inv "github.com/mbriggs/grail/examples/sqlite/inventory"
	"github.com/mbriggs/grail/internal/testcases"
	"github.com/mbriggs/grail/internal/testdb"
	"github.com/mbriggs/grail/record"
)

func TestPlacementDraft(t *testing.T) {
	t.Parallel()
	placementTrace(t)
}

func TestRailsPlacementDraft(t *testing.T) {
	root := testcases.Reference(t, "GRAIL_RAILS_ROOT")
	compareActiveRecord(t, root, testdb.Postgres(t).Config().ConnString(), "placement.rb", nil, placementTrace(t))
}

func placementTrace(t *testing.T) []any {
	t.Helper()
	ctx, db := catalog(t)
	owner := inv.Warehouse{Region: "CA", Code: "B"}
	open := func(suggested, want string, draft bool, count int) (inv.Placement, []any) {
		t.Helper()
		// Open keeps one physical connection. Even an attempted write
		// during lookup should fail before the editor sees a placement.
		if _, err := db.Exec(ctx, "PRAGMA query_only=ON"); err != nil {
			t.Fatal(err)
		}
		before := len(db.binds)
		row, err := owner.PlacementFor(ctx, db, 1, suggested)
		if _, resetErr := db.Exec(ctx, "PRAGMA query_only=OFF"); resetErr != nil {
			t.Fatal(resetErr)
		}
		if err != nil || len(db.binds) != before+1 || row.ProductID != 1 || row.Region != owner.Region || row.WarehouseCode != owner.Code || row.Aisle != want || (row.ID == 0) != draft {
			t.Fatalf("open %q: %+v, %v, queries %d", suggested, row, err, len(db.binds)-before)
		}
		var n int
		if err := record.ScanRow(ctx, db, "SELECT count(*) FROM placements", nil, &n); err != nil || n != count {
			t.Fatal(n, err)
		}
		return row, []any{row.ID == 0, row.ProductID, row.Region, row.WarehouseCode, row.Aisle, n}
	}
	first, a := open("7", "7", true, 3)
	second, b := open("8", "8", true, 3)
	slots := inv.Warehouses.Placements.For(&owner)
	first.Aisle = "9"
	saved, err := slots.Save(ctx, db, first)
	if err != nil {
		t.Fatal(err)
	}
	found, c := open("10", "9", false, 4)
	if saved.ID != found.ID || inv.Placements.Changes(found).Any() {
		t.Fatal(saved, found)
	}
	var constraint interface{ Code() int }
	if _, err := slots.Save(ctx, db, second); !errors.As(err, &constraint) || constraint.Code() != 2067 {
		t.Fatalf("want SQLITE_CONSTRAINT_UNIQUE, got %v", err)
	}
	_, d := open("11", "9", false, 4)
	canceled, cancel := context.WithCancel(ctx)
	cancel()
	if row, err := owner.PlacementFor(canceled, db, 3, "12"); !errors.Is(err, context.Canceled) || row.Aisle != "" {
		t.Fatal(row, err)
	}
	return []any{a, b, c, "conflict", d}
}
