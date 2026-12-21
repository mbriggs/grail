package sqlite

import (
	"slices"
	"testing"

	"github.com/mbriggs/grail/arel"
	inv "github.com/mbriggs/grail/examples/sqlite/inventory"
	"github.com/mbriggs/grail/record"
)

func TestInventoryValueOrder(t *testing.T) {
	t.Parallel()
	ctx, db := catalog(t)
	p := inv.Products
	first := arel.Values(arel.NumberOf(p.CategoryID)).ThenNull().Then(2)
	rows, err := record.RelationOf(p).Preload(p.Category).InOrderOf(first).Order(p.Name.Asc()).All(ctx, db)
	if err != nil || len(rows) != 3 || rows[0].Name != "Mug" || rows[0].Category != nil || rows[1].Name != "Black" || rows[1].Category == nil || rows[1].Category.Name != "Tea" {
		t.Fatal(rows, err)
	}
	w := inv.Warehouses
	warehouses, err := record.RelationOf(w).InOrderOf(arel.Values(arel.ColumnOf(w.Region), "us").KeepOthers()).Order(w.Code.Asc()).All(ctx, db)
	if err != nil || len(warehouses) != 3 || warehouses[0].Region != "US" || warehouses[1].Code != "A" {
		t.Fatal(warehouses, err)
	}
	q := record.RelationOf(p).As("items").InOrderOf(arel.Values(arel.TextColumn[*inv.Product](p.Name.Name()).Lower()).ThenGroup("mug", "black")).Order(p.ID.Desc())
	ids, err := record.Pluck(ctx, db, p.ID.SelectFrom(q))
	if err != nil || !slices.Equal(ids, []int64{3, 2}) {
		t.Fatal(ids, err)
	}
	if n, countErr := q.Count(ctx, db); countErr != nil || n != 2 {
		t.Fatal(n, countErr)
	}
	last, err := q.Last(ctx, db)
	if err != nil || last.ID != 2 {
		t.Fatal(last, err)
	}
}

func TestAssociationValueOrder(t *testing.T) {
	t.Parallel()
	ctx, db := catalog(t)
	p, c, w, l := inv.Products, inv.Categories, inv.Warehouses, inv.Placements
	inverse := p.Category.InOrderOf(arel.Values(arel.NumberOf(c.ID), 1).KeepOthers())
	products := c.Products.InOrderOf(arel.Values(arel.ColumnOf(p.Name), "Black", "Green")).Preload(inverse)
	cat, err := record.RelationOf(c).Where(c.ID.Eq(2)).Preload(products).First(ctx, db)
	// Count the root query and each preload batch.
	if err != nil || len(cat.Products) != 2 || cat.Products[0].ID != 2 || cat.Products[0].Category != cat || !slices.Equal(db.binds, []int{2, 3}) {
		t.Fatal(cat, err, db.binds)
	}
	db.binds = nil
	filtered := p.Category.InOrderOf(arel.Values(arel.NumberOf(c.ID), 1))
	cat, err = record.RelationOf(c).Where(c.ID.Eq(2)).Preload(c.Products.Preload(filtered)).First(ctx, db)
	if err != nil || len(cat.Products) != 2 || cat.Products[0].Category != nil || !slices.Equal(db.binds, []int{2, 1, 2}) {
		t.Fatal(cat, err, db.binds)
	}
	path := p.WarehousesThroughPlacements
	pref := path.InOrderOfThrough(arel.Values(arel.ColumnOf(l.Aisle), "1", "4")).InOrderOf(arel.Values(arel.ColumnOf(w.Region), "ca", "us"))
	rows, err := record.RelationOf(p).Preload(pref).Order(p.ID.Asc()).All(ctx, db)
	if err != nil || len(rows) != 3 {
		t.Fatal(rows, err)
	}
	first := rows[0].WarehousesThroughPlacements
	if len(first) != 2 || first[0].Region != "US" || first[1].Region != "CA" || len(rows[1].WarehousesThroughPlacements) != 0 {
		t.Fatal(rows)
	}
}
