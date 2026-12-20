package sqlite

import (
	"database/sql"
	"testing"

	"github.com/mbriggs/grail/arel"
	inv "github.com/mbriggs/grail/examples/sqlite/inventory"
	"github.com/mbriggs/grail/internal/errtree"
	record "github.com/mbriggs/grail/record/core"
	orm "github.com/mbriggs/grail/record/sqlite"
)

func TestNoneInventory(t *testing.T) {
	t.Parallel()
	ctx, db := catalog(t)
	p := inv.Products
	if rows, err := p.InOrderOf(arel.Values(p.ID)).All(ctx, nil); err != nil || len(rows) != 0 {
		t.Fatal(rows, err)
	}
	if n, err := p.InOrderOf(arel.Values(p.ID).KeepOthers()).Count(ctx, db); err != nil || n != 3 {
		t.Fatal(n, err)
	}
	q := p.None().Preload(p.Category).Limit(1).Where(p.ID.Eq(1))
	if rows, err := q.All(ctx, nil); err != nil || rows == nil || len(rows) != 0 {
		t.Fatal(rows, err)
	}
	if _, err := q.Last(ctx, nil); !errtree.Exact(err, sql.ErrNoRows) {
		t.Fatal(err)
	}
	if _, err := q.Sole(ctx, nil); !errtree.Exact(err, sql.ErrNoRows) {
		t.Fatal(err)
	}
	if _, err := q.FindMany(ctx, nil, inv.Products.Key(1)); !errtree.Exact(err, sql.ErrNoRows) {
		t.Fatal(err)
	}
	if ok, err := q.Contains(ctx, nil, inv.Product{ID: 1}); err != nil || ok {
		t.Fatal(ok, err)
	}
	if n, err := q.UpdateAll(ctx, nil, p.Name.Set("changed")); err != nil || n != 0 {
		t.Fatal(n, err)
	}
	if n, err := q.DeleteAll(ctx, nil); err != nil || n != 0 {
		t.Fatal(n, err)
	}
	if _, err := orm.Pick(ctx, nil, p.Name.SelectFrom(q)); !errtree.Exact(err, sql.ErrNoRows) {
		t.Fatal(err)
	}
	if n, err := orm.Pick(ctx, nil, arel.Sum(q, p.InventoryCount)); err != nil || n != 0 {
		t.Fatal(n, err)
	}
	if n, err := orm.Pick(ctx, nil, arel.Minimum(q, p.Name)); err != nil || n != nil {
		t.Fatal(n, err)
	}
	type group struct {
		Category *int64
		Count    int64
	}
	grouped := arel.SelectInto(q.Query().GroupBy(p.CategoryID),
		arel.IntoNull(p.CategoryID, func(g *group) **int64 { return &g.Category }),
		arel.Into(p.ID.Count(), func(g *group) *int64 { return &g.Count }))
	if rows, err := orm.Pluck(ctx, nil, grouped); err != nil || len(rows) != 0 {
		t.Fatal(rows, err)
	}
	if err := q.InBatches(ctx, nil, record.BatchOptions[inv.Product]{}, func(orm.Relation[inv.Product]) error { t.Fatal("empty batch"); return nil }); err != nil {
		t.Fatal(err)
	}
	rows, err := p.Preload(p.Category, p.WarehousesThroughPlacements).All(ctx, db)
	if err != nil || len(rows) != 3 {
		t.Fatal(rows, err)
	}
	if err := orm.Preload(ctx, nil, rows, p.Category.None(), p.WarehousesThroughPlacements.None()); err != nil {
		t.Fatal(err)
	}
	for _, row := range rows {
		if row.Category != nil || row.WarehousesThroughPlacements == nil || len(row.WarehousesThroughPlacements) != 0 {
			t.Fatal(row)
		}
	}
	if n, err := p.Where(p.ID.InQuery(p.ID.SelectFrom(q))).Count(ctx, db); err != nil || n != 0 {
		t.Fatal(n, err)
	}
}

func TestNoneInverseAndLinkOrder(t *testing.T) {
	t.Parallel()
	ctx, db := catalog(t)
	p, c := inv.Products, inv.Categories
	// No inverse reuse when the inverse itself is explicitly empty.
	cat, err := c.Where(c.ID.Eq(2)).Preload(c.Products.Preload(p.Category.None())).First(ctx, db)
	if err != nil || len(cat.Products) != 2 || len(db.binds) != 2 {
		t.Fatal(cat, err, db.binds)
	}
	for _, product := range cat.Products {
		if product.Category != nil {
			t.Fatal("empty inverse reused the parent")
		}
	}
	// Empty priorities on either edge must avoid the association query.
	category := p.Category.InOrderOf(arel.Values(c.ID))
	warehouses := p.WarehousesThroughPlacements.InOrderOfThrough(arel.Values(inv.Placements.ID))
	if err := orm.Preload(ctx, nil, cat.Products, category, warehouses); err != nil {
		t.Fatal(err)
	}
	for _, product := range cat.Products {
		if product.Category != nil || product.WarehousesThroughPlacements == nil || len(product.WarehousesThroughPlacements) != 0 {
			t.Fatal(product)
		}
	}
}

func TestNoneRejectsInvalidScope(t *testing.T) {
	ctx := t.Context()
	p := inv.Products
	base := p.None()
	for _, fields := range [][]record.Assignment[inv.Product]{nil, {p.Name.Set("a"), p.Name.Set("b")}, {p.Name.Default()}} {
		if _, err := base.Limit(1).UpdateAll(ctx, nil, fields...); err == nil {
			t.Errorf("accepted invalid assignments %v", fields)
		}
	}
	for _, q := range []orm.Relation[inv.Product]{base.Limit(-1), base.Offset(-1), base.Where(p.Name.Expr().ILike("tea"))} {
		_, all := q.All(ctx, nil)
		_, take := q.Take(ctx, nil)
		_, last := q.Last(ctx, nil)
		_, first := q.FirstN(ctx, nil, 0)
		_, many := q.FindMany(ctx, nil, inv.Products.Key(1))
		_, update := q.UpdateAll(ctx, nil, p.Name.Set("Tea"))
		_, del := q.DeleteAll(ctx, nil)
		_, touch := p.TouchWhere(ctx, nil, q)
		_, counters := p.UpdateCountersWhere(ctx, nil, q, record.Add(p.InventoryCount, 1))
		for method, err := range map[string]error{"All": all, "Take": take, "Last": last, "FirstN": first, "FindMany": many, "UpdateAll": update, "DeleteAll": del, "TouchWhere": touch, "UpdateCountersWhere": counters} {
			if err == nil || errtree.Exact(err, sql.ErrNoRows) {
				t.Errorf("%s hid invalid scope: %v", method, err)
			}
		}
	}
}

func TestEmptyBatchScope(t *testing.T) {
	ctx := t.Context()
	p := inv.Products
	for _, q := range []orm.Relation[inv.Product]{p.None(), p.Limit(0)} {
		for _, invalid := range []bool{false, true} {
			scope := q
			if invalid {
				scope = q.Where(p.Name.Expr().ILike("tea"))
			}
			opts := record.BatchOptions[inv.Product]{}
			loaded := scope.FindInBatches(ctx, nil, opts, func([]inv.Product) error { t.Fatal("unexpected loaded page"); return nil })
			for _, ranges := range []bool{false, true} {
				opts.UseRanges = ranges
				pages := scope.InBatches(ctx, nil, opts, func(orm.Relation[inv.Product]) error { t.Fatal("unexpected relation page"); return nil })
				if (loaded != nil) != invalid || (pages != nil) != invalid {
					t.Errorf("invalid=%t ranges=%t loaded=%v pages=%v", invalid, ranges, loaded, pages)
				}
			}
		}
	}
}

func TestEmptyPreloadChecksScopesBeforeClearing(t *testing.T) {
	ctx := t.Context()
	p, c := inv.Products, inv.Categories
	category := &inv.Category{ID: 2}
	rows := []inv.Product{{ID: 1, Category: category, WarehousesThroughPlacements: []inv.Warehouse{{Region: "CA"}}}}
	// The owner has no category key. A missing reference and an explicitly
	// empty edge must both reject invalid scopes without issuing SQL.
	bad := c.Name.Expr().ILike("tea")
	for _, path := range []orm.Preloader[inv.Product]{
		p.Category.Where(bad),
		p.Category.None().Where(bad),
		p.WarehousesThroughPlacements.WhereThrough(inv.Placements.Aisle.Expr().ILike("a")).None(),
	} {
		if err := orm.Preload(ctx, nil, rows, path); err == nil {
			t.Error("accepted PostgreSQL-only preload filter")
		}
		if rows[0].Category != category || len(rows[0].WarehousesThroughPlacements) != 1 {
			t.Fatal("invalid preload cleared existing edge")
		}
	}
	if err := orm.Preload(ctx, nil, rows, p.Category, p.WarehousesThroughPlacements.None()); err != nil {
		t.Fatal(err)
	}
	if rows[0].Category != nil || rows[0].WarehousesThroughPlacements == nil || len(rows[0].WarehousesThroughPlacements) != 0 {
		t.Fatal("valid empty preload left stale data")
	}
}

func TestZeroInventoryPage(t *testing.T) {
	t.Parallel()
	ctx, db := catalog(t)
	p := inv.Products
	q := p.Preload(p.Category).Limit(0)
	if _, err := q.Take(ctx, nil); !errtree.Exact(err, sql.ErrNoRows) {
		t.Fatal(err)
	}
	if _, err := q.Last(ctx, nil); !errtree.Exact(err, sql.ErrNoRows) {
		t.Fatal(err)
	}
	if _, err := q.First(ctx, nil); !errtree.Exact(err, sql.ErrNoRows) {
		t.Fatal(err)
	}
	if _, err := orm.Pick(ctx, nil, p.Name.SelectFrom(q)); !errtree.Exact(err, sql.ErrNoRows) {
		t.Fatal(err)
	}
	type item struct{ ID int64 }
	rows, err := orm.Pluck(ctx, nil, arel.SelectInto(q, arel.Into(p.ID, func(i *item) *int64 { return &i.ID })))
	if err != nil || rows == nil || len(rows) != 0 {
		t.Fatal(rows, err)
	}
	if max, err := orm.Pick(ctx, nil, arel.Maximum(q, p.ID)); err != nil || max != nil {
		t.Fatal(max, err)
	}
	count := arel.CountOf(q, p.CategoryID)
	if n, err := orm.Pick(ctx, nil, count); err != nil || n != 0 {
		t.Fatal(n, err)
	}
	if n, err := orm.Pick(ctx, db, arel.Scalar[*inv.Product](count).SelectFrom(p)); err != nil || n != 0 {
		t.Fatal(n, err)
	}
	if n, err := orm.Pick(ctx, db, arel.CountOf(q.Limit(3), p.CategoryID)); err != nil || n != 2 {
		t.Fatal(n, err)
	}
	bad := q.Where(arel.TextColumn[*inv.Product]("name").ILike("%"))
	if _, err := orm.Pluck(ctx, nil, p.Name.SelectFrom(bad)); err == nil {
		t.Fatal("accepted PostgreSQL predicate")
	}
}
