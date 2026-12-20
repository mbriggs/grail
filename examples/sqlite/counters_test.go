package sqlite

import (
	"errors"
	"path/filepath"
	"testing"
	"time"

	"github.com/mbriggs/grail/arel"
	"github.com/mbriggs/grail/cable"
	inv "github.com/mbriggs/grail/examples/sqlite/inventory"
	record "github.com/mbriggs/grail/record/core"
)

func TestAdjustStock(t *testing.T) {
	t.Parallel()
	ctx := t.Context()
	db, err := Open(ctx, filepath.Join(t.TempDir(), "shop.sqlite"))
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	p := inv.Products
	first, err := (inv.ProductInput{Name: "Tea", InventoryCount: 4}).Create(ctx, db)
	if err != nil {
		t.Fatal(err)
	}
	// Reject a mixed update before reaching the database.
	if _, err := inv.Products.UpdateCounters(ctx, nil, first.ID, record.Add(p.InventoryCount, 1), record.Add(p.CategoryID, 1)); err == nil {
		t.Fatal("foreign key accepted as a counter")
	}
	var changes []StockChange
	stock := Stock{OnChange: func(c StockChange) { changes = append(changes, c) }}
	for _, delta := range []int64{3, -2} {
		if _, err := stock.Adjust(ctx, db, first.ID, delta); err != nil {
			t.Fatal(err)
		}
	}
	if len(changes) != 2 || changes[0] != (StockChange{first.ID, 7, 1}) || changes[1] != (StockChange{first.ID, 5, 2}) {
		t.Fatal(changes)
	}
	if _, err := inv.Products.Update(ctx, db, first.ID, first.LockVersion, p.InventoryCount.Set(30)); !errors.Is(err, record.ErrStale) {
		t.Fatal(err)
	}
	if _, err := stock.Adjust(ctx, db, first.ID, -6); err == nil {
		t.Fatal("negative stock")
	}
	if _, err := db.ExecContext(ctx, "CREATE TRIGGER fail BEFORE INSERT ON grail_cable_messages BEGIN SELECT raise(ABORT,'full'); END"); err != nil {
		t.Fatal(err)
	}
	if _, err := stock.Adjust(ctx, db, first.ID, 3); err == nil {
		t.Fatal("failed broadcast should roll back stock")
	}
	if n, err := (cable.SQLite{DB: db}).Head(ctx, StockTopic); err != nil || n != 2 || len(changes) != 2 {
		t.Fatal(n, changes, err)
	}
	stamp := time.Unix(1711111111, 0).UTC()
	rows, err := inv.Products.UpdateCountersWhere(ctx, db, p.Where(p.LockVersion.Eq(2)), record.Add(p.InventoryCount, -1), record.TouchAt(p.UpdatedAt, stamp))
	if err != nil || len(rows) != 1 || rows[0].InventoryCount != 4 || !rows[0].UpdatedAt.Equal(stamp) || rows[0].LockVersion != 3 {
		t.Fatal(rows, err)
	}
}

func TestGroupedStockChanges(t *testing.T) {
	t.Parallel()
	ctx, db := catalog(t)
	p := inv.Products
	page := p.Join(p.Placements.Join("places")).GroupBy(p.ID).Having(arel.Count[*inv.Product]().Gt(0)).Order(p.ID.Asc()).Limit(1)
	rows, err := p.UpdateCountersWhere(ctx, db, page, record.Add(p.InventoryCount, 2))
	if err != nil || len(rows) != 1 || rows[0].ID != 1 || rows[0].InventoryCount != 6 || rows[0].LockVersion != 1 {
		t.Fatal(rows, err)
	}
	stamp := time.Unix(1700000000, 0).UTC()
	rows, err = p.TouchWhere(ctx, db, page.Offset(1), record.TouchOptions[inv.Product]{Time: &stamp})
	if err != nil || len(rows) != 1 || rows[0].ID != 2 || !rows[0].UpdatedAt.Equal(stamp) || rows[0].LockVersion != 1 {
		t.Fatal(rows, err)
	}
	rows, err = p.TouchWhere(ctx, nil, page.None())
	if err != nil || len(rows) != 0 || len(db.binds) != 2 {
		t.Fatal(rows, err, db.binds)
	}
	if _, err := p.UpdateCountersWhere(ctx, nil, p.GroupBy(p.CategoryID).Where(p.ID.Eq(1)), record.Add(p.InventoryCount, 1)); err == nil {
		t.Fatal("accepted a non-key group")
	}
}
