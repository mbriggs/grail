package sqlite

import (
	"errors"
	"path/filepath"
	"testing"
	"time"

	"github.com/mbriggs/grail/arel"
	"github.com/mbriggs/grail/cable"
	inv "github.com/mbriggs/grail/examples/sqlite/inventory"
	"github.com/mbriggs/grail/internal/testcases"
	"github.com/mbriggs/grail/record"
	"github.com/mbriggs/grail/record/sqlite"
)

func TestAdjustStock(t *testing.T) {
	t.Parallel()
	ctx := t.Context()
	db, err := Open(ctx, filepath.Join(t.TempDir(), "shop.sqlite"))
	if err != nil {
		t.Fatal(err)
	}
	defer testcases.Close(t, db)
	p := inv.Products
	first, err := (inv.ProductInput{Name: "Tea", InventoryCount: 4}).Create(ctx, sqlite.Wrap(db))
	if err != nil {
		t.Fatal(err)
	}
	// Reject a mixed update before reaching the database.
	if _, updateCountersErr := inv.Products.UpdateCounters(ctx, nil, first.ID, record.Add(p.InventoryCount, 1), record.Add(p.CategoryID, 1)); updateCountersErr == nil {
		t.Fatal("foreign key accepted as a counter")
	}
	var changes []StockChange
	stock := Stock{OnChange: func(c StockChange) { changes = append(changes, c) }}
	for _, delta := range []int64{3, -2} {
		if _, adjustErr := stock.Adjust(ctx, db, first.ID, delta); adjustErr != nil {
			t.Fatal(adjustErr)
		}
	}
	if len(changes) != 2 || changes[0] != (StockChange{first.ID, 7, 1}) || changes[1] != (StockChange{first.ID, 5, 2}) {
		t.Fatal(changes)
	}
	if _, updateErr := inv.Products.Update(ctx, sqlite.Wrap(db), first.ID, first.LockVersion, p.InventoryCount.Set(30)); !errors.Is(updateErr, record.ErrStale) {
		t.Fatal(updateErr)
	}
	if _, adjustErr := stock.Adjust(ctx, db, first.ID, -6); adjustErr == nil {
		t.Fatal("negative stock")
	}
	if _, execErr := db.ExecContext(ctx, "CREATE TRIGGER fail BEFORE INSERT ON grail_cable_messages BEGIN SELECT raise(ABORT,'full'); END"); execErr != nil {
		t.Fatal(execErr)
	}
	if _, adjustErr := stock.Adjust(ctx, db, first.ID, 3); adjustErr == nil {
		t.Fatal("failed broadcast should roll back stock")
	}
	if n, headErr := (cable.SQLite{DB: sqlite.Wrap(db)}).Head(ctx, StockTopic); headErr != nil || n != 2 || len(changes) != 2 {
		t.Fatal(n, changes, headErr)
	}
	stamp := time.Unix(1711111111, 0).UTC()
	rows, err := inv.Products.UpdateCountersWhere(ctx, sqlite.Wrap(db), p.Where(p.LockVersion.Eq(2)), record.Add(p.InventoryCount, -1), record.TouchAt(p.UpdatedAt, stamp))
	if err != nil || len(rows) != 1 || rows[0].InventoryCount != 4 || !rows[0].UpdatedAt.Equal(stamp) || rows[0].LockVersion != 3 {
		t.Fatal(rows, err)
	}
	saved, err := p.Find(ctx, sqlite.Wrap(db), first.ID)
	if err != nil || !saved.UpdatedAt.Equal(stamp) || saved.InventoryCount != 4 || saved.LockVersion != 3 {
		t.Fatal(saved, err)
	}
}

func TestGroupedStockChanges(t *testing.T) {
	t.Parallel()
	ctx, db := catalog(t)
	p := inv.Products
	page := record.RelationOf(p).Join(p.Placements.Join("places")).GroupBy(arel.NumberOf(p.ID)).Having(arel.Count[*inv.Product]().Gt(0)).Order(p.ID.Asc()).Limit(1)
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
	if _, err := p.UpdateCountersWhere(ctx, nil, record.RelationOf(p).GroupBy(arel.NumberOf(p.CategoryID)).Where(p.ID.Eq(1)), record.Add(p.InventoryCount, 1)); err == nil {
		t.Fatal("accepted a non-key group")
	}
}
