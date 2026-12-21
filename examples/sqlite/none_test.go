package sqlite

import (
	"database/sql"
	"testing"

	"github.com/mbriggs/grail/arel"
	inv "github.com/mbriggs/grail/examples/sqlite/inventory"
	"github.com/mbriggs/grail/internal/errtree"
	"github.com/mbriggs/grail/record"
	"github.com/mbriggs/grail/record/sqlite"
)

func TestNoneInventory(t *testing.T) {
	t.Parallel()
	ctx, db := catalog(t)
	p := inv.Products
	if rows, err := record.RelationOf(p).InOrderOf(arel.Values(arel.NumberOf(p.ID))).All(ctx, nil); err != nil || len(rows) != 0 {
		t.Fatal(rows, err)
	}
	if n, err := record.RelationOf(p).InOrderOf(arel.Values(arel.NumberOf(p.ID)).KeepOthers()).Count(ctx, db); err != nil || n != 3 {
		t.Fatal(n, err)
	}
	q := record.RelationOf(p).None().Preload(p.Category).Limit(1).Where(p.ID.Eq(1))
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
	// Supply the dialect without a connection so any unexpected query fails.
	offline := sqlite.Wrap(nil)
	if _, err := record.Pick(ctx, offline, p.Name.SelectFrom(q)); !errtree.Exact(err, sql.ErrNoRows) {
		t.Fatal(err)
	}
	if n, err := record.Pick(ctx, offline, arel.Sum(q, arel.NumberOf(p.InventoryCount))); err != nil || n != 0 {
		t.Fatal(n, err)
	}
	if n, err := record.Pick(ctx, offline, arel.Minimum(q, arel.ColumnOf(p.Name).Expr())); err != nil || n != nil {
		t.Fatal(n, err)
	}
	type group struct {
		Category *int64
		Count    int64
	}
	grouped := arel.SelectInto(q.Query().GroupBy(arel.NumberOf(p.CategoryID)),
		arel.IntoNull(arel.NumberOf(p.CategoryID), func(g *group) **int64 { return &g.Category }),
		arel.Into(arel.NumberOf(p.ID).Count(), func(g *group) *int64 { return &g.Count }))
	if rows, err := record.Pluck(ctx, offline, grouped); err != nil || len(rows) != 0 {
		t.Fatal(rows, err)
	}
	if err := q.InBatches(ctx, nil, record.BatchOptions[inv.Product]{}, func(record.Relation[inv.Product]) error { t.Fatal("empty batch"); return nil }); err != nil {
		t.Fatal(err)
	}
	rows, err := record.RelationOf(p).Preload(p.Category, p.WarehousesThroughPlacements).All(ctx, db)
	if err != nil || len(rows) != 3 {
		t.Fatal(rows, err)
	}
	if err := record.Preload(ctx, nil, rows, p.Category.None(), p.WarehousesThroughPlacements.None()); err != nil {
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
	cat, err := record.RelationOf(c).Where(c.ID.Eq(2)).Preload(c.Products.Preload(p.Category.None())).First(ctx, db)
	if err != nil || len(cat.Products) != 2 || len(db.binds) != 2 {
		t.Fatal(cat, err, db.binds)
	}
	for _, product := range cat.Products {
		if product.Category != nil {
			t.Fatal("empty inverse reused the parent")
		}
	}
	// Empty priorities on either edge must avoid the association query.
	category := p.Category.InOrderOf(arel.Values(arel.NumberOf(c.ID)))
	warehouses := p.WarehousesThroughPlacements.InOrderOfThrough(arel.Values(arel.NumberOf(inv.Placements.ID)))
	if err := record.Preload(ctx, nil, cat.Products, category, warehouses); err != nil {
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
	for _, fields := range [][]record.Assignment[inv.Product]{nil, {p.Name.Set("a"), p.Name.Set("b")}, {arel.ColumnOf(p.Name).Default()}} {
		if _, err := base.Limit(1).UpdateAll(ctx, nil, fields...); err == nil {
			t.Errorf("accepted invalid assignments %v", fields)
		}
	}
	for _, q := range []record.Relation[inv.Product]{record.RelationOf(base.Limit(-1)), record.RelationOf(base.Offset(-1)), record.RelationOf(base).Where(arel.ColumnOf(p.Name).Expr().ILike("tea"))} {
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
	for _, q := range []record.Relation[inv.Product]{record.RelationOf(p.None()), record.RelationOf(p.Limit(0))} {
		for _, invalid := range []bool{false, true} {
			scope := q
			if invalid {
				scope = q.Where(arel.ColumnOf(p.Name).Expr().ILike("tea"))
			}
			opts := record.BatchOptions[inv.Product]{}
			loaded := scope.FindInBatches(ctx, nil, opts, func([]inv.Product) error { t.Fatal("unexpected loaded page"); return nil })
			for _, ranges := range []bool{false, true} {
				opts.UseRanges = ranges
				pages := scope.InBatches(ctx, nil, opts, func(record.Relation[inv.Product]) error { t.Fatal("unexpected relation page"); return nil })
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
	bad := arel.ColumnOf(c.Name).Expr().ILike("tea")
	for _, path := range []record.Preloader[inv.Product]{
		p.Category.Where(bad),
		p.Category.None().Where(bad),
		p.WarehousesThroughPlacements.WhereThrough(arel.ColumnOf(inv.Placements.Aisle).Expr().ILike("a")).None(),
	} {
		if err := record.Preload(ctx, nil, rows, path); err == nil {
			t.Error("accepted PostgreSQL-only preload filter")
		}
		if rows[0].Category != category || len(rows[0].WarehousesThroughPlacements) != 1 {
			t.Fatal("invalid preload cleared existing edge")
		}
	}
	if err := record.Preload(ctx, nil, rows, p.Category, p.WarehousesThroughPlacements.None()); err != nil {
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
	q := record.RelationOf(p).Preload(p.Category).Limit(0)
	if _, err := q.Take(ctx, nil); !errtree.Exact(err, sql.ErrNoRows) {
		t.Fatal(err)
	}
	if _, err := q.Last(ctx, nil); !errtree.Exact(err, sql.ErrNoRows) {
		t.Fatal(err)
	}
	if _, err := q.First(ctx, nil); !errtree.Exact(err, sql.ErrNoRows) {
		t.Fatal(err)
	}
	// Supply the dialect without a connection so any unexpected query fails.
	offline := sqlite.Wrap(nil)
	if _, err := record.Pick(ctx, offline, p.Name.SelectFrom(q)); !errtree.Exact(err, sql.ErrNoRows) {
		t.Fatal(err)
	}
	type item struct{ ID int64 }
	rows, err := record.Pluck(ctx, offline, arel.SelectInto(q, arel.Into(arel.NumberOf(p.ID), func(i *item) *int64 { return &i.ID })))
	if err != nil || rows == nil || len(rows) != 0 {
		t.Fatal(rows, err)
	}
	if max, err := record.Pick(ctx, offline, arel.Maximum(q, arel.NumberOf(p.ID).Expr())); err != nil || max != nil {
		t.Fatal(max, err)
	}
	count := arel.CountOf(q, arel.NumberOf(p.CategoryID))
	if n, err := record.Pick(ctx, offline, count); err != nil || n != 0 {
		t.Fatal(n, err)
	}
	if n, err := record.Pick(ctx, db, arel.Scalar[*inv.Product](count).SelectFrom(record.RelationOf(p))); err != nil || n != 0 {
		t.Fatal(n, err)
	}
	if n, err := record.Pick(ctx, db, arel.CountOf(q.Limit(3), arel.NumberOf(p.CategoryID))); err != nil || n != 2 {
		t.Fatal(n, err)
	}
	bad := q.Where(arel.TextColumn[*inv.Product]("name").ILike("%"))
	if _, err := record.Pluck(ctx, offline, p.Name.SelectFrom(bad)); err == nil {
		t.Fatal("accepted PostgreSQL predicate")
	}
}
