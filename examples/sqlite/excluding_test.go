package sqlite

import (
	"testing"

	inv "github.com/mbriggs/grail/examples/sqlite/inventory"
	"github.com/mbriggs/grail/record"
)

func TestWarehouseExclusions(t *testing.T) {
	t.Parallel()
	ctx, db := catalog(t)
	w, p := inv.Warehouses, inv.Products
	excluded := inv.Warehouse{Region: "ca", Code: "B"}
	q := w.Order(w.Region.Asc(), w.Code.Asc())
	for name, scope := range map[string]record.Relation[inv.Warehouse]{
		"row":   record.RelationOf(q).Excluding(excluded),
		"query": record.RelationOf(q).ExcludingQuery(q.As("inner").Limit(1).Offset(1)),
	} {
		t.Run(name, func(t *testing.T) {
			db.binds = nil
			rows, err := scope.All(ctx, db)
			if err != nil || len(rows) != 2 || rows[0].Code != "A" || rows[1].Region != "US" || len(db.binds) != 1 {
				t.Fatal(rows, db.binds, err)
			}
		})
	}
	path := p.WarehousesThroughPlacements.Excluding(inv.Warehouse{Region: "ca", Code: "A"})
	rows, err := record.RelationOf(p).Order(p.ID.Asc()).Preload(path).All(ctx, db)
	if err != nil || len(rows) != 3 || len(rows[0].WarehousesThroughPlacements) != 1 || rows[0].WarehousesThroughPlacements[0].Region != "US" || len(rows[1].WarehousesThroughPlacements) != 0 {
		t.Fatal(rows, err)
	}
	n, err := record.RelationOf(w).Where(w.Region.Eq("ca")).ExcludingQuery(q.Limit(1)).DeleteAll(ctx, db)
	if err != nil || n != 1 {
		t.Fatal(n, err)
	}
}
