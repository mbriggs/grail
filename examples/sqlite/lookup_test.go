package sqlite

import (
	"database/sql"
	"errors"
	"testing"

	inv "grail/examples/sqlite/inventory"
	"grail/record"
)

func TestPlacementLookup(t *testing.T) {
	t.Parallel()
	ctx, db := catalog(t)
	p, w := inv.Placements, inv.Warehouses
	match := w.Placements.For(inv.Warehouse{Region: "ca", Code: "A"}).Where(p.ProductID.Eq(3))
	lookup := record.Lookup[inv.Placement]{Match: match.CreateWith(p.Aisle.Set("8")), UniqueIndex: "product_at_warehouse"}
	tx, err := db.BeginTx(ctx, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer tx.Rollback()
	created, ok, err := inv.Placements.CreateOrFind(ctx, tx, lookup)
	if err != nil || !ok || created.Region != "ca" || created.WarehouseCode != "A" || created.ProductID != 3 || created.Aisle != "8" {
		t.Fatal(created, ok, err)
	}
	lookup.Match = match.CreateWith(p.Aisle.Set("9"))
	existing, ok, err := inv.Placements.CreateOrFind(ctx, tx, lookup)
	if err != nil || ok || existing.ID != created.ID || existing.Aisle != "8" {
		t.Fatal(existing, ok, err)
	}
	lookup.Match = match.Where(p.Aisle.Eq("9"))
	if _, ok, err := inv.Placements.FindOrCreate(ctx, tx, lookup); ok || !errors.Is(err, sql.ErrNoRows) {
		t.Fatal(ok, err)
	}
	if err := tx.Rollback(); err != nil {
		t.Fatal(err)
	}
	if n, err := match.Count(ctx, db); err != nil || n != 0 {
		t.Fatal(n, err)
	}
}

func TestConcurrentFindOrCreate(t *testing.T) {
	t.Parallel()
	ctx, db := catalog(t)
	db.SetMaxOpenConns(2)
	a, err := db.Conn(ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer a.Close()
	b, err := db.Conn(ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer b.Close()
	c := inv.Categories
	type result struct {
		row     inv.Category
		created bool
		err     error
	}
	ready := make(chan struct{})
	results := make(chan result, 2)
	for _, conn := range []*sql.Conn{a, b} {
		go func() {
			<-ready
			row, created, err := inv.Categories.FindOrCreate(ctx, conn, record.Lookup[inv.Category]{Match: c.Where(c.Name.Eq("New").And(c.ParentID.IsNull()))})
			results <- result{row, created, err}
		}()
	}
	close(ready)
	x, y := <-results, <-results
	if x.err != nil || y.err != nil || x.created == y.created || x.row.ID != y.row.ID || x.row.Name != "New" || y.row.ParentID != nil {
		t.Fatal(x, y)
	}
}
