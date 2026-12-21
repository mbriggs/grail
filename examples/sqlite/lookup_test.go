package sqlite

import (
	"database/sql"
	"errors"
	"testing"

	inv "github.com/mbriggs/grail/examples/sqlite/inventory"
	"github.com/mbriggs/grail/internal/testcases"
	"github.com/mbriggs/grail/record"
	"github.com/mbriggs/grail/record/sqlite"
)

func TestPlacementLookup(t *testing.T) {
	t.Parallel()
	ctx, db := catalog(t)
	p, w := inv.Placements, inv.Warehouses
	match := w.Placements.For(&inv.Warehouse{Region: "ca", Code: "A"}).Where(p.ProductID.Eq(3))
	lookup := record.Lookup[inv.Placement]{Match: match.CreateWith(p.Aisle.Set("8"), p.WarehouseCode.Set("B")), UniqueIndex: "product_at_warehouse"}
	tx, err := db.pool.BeginTx(ctx, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer testcases.Rollback(t, tx)
	records := sqlite.Wrap(tx)
	created, ok, err := inv.Placements.CreateOrFind(ctx, records, lookup)
	if err != nil || !ok || created.Region != "ca" || created.WarehouseCode != "A" || created.ProductID != 3 || created.Aisle != "8" {
		t.Fatal(created, ok, err)
	}
	lookup.Match = match.CreateWith(p.Aisle.Set("9"))
	existing, ok, err := inv.Placements.CreateOrFind(ctx, records, lookup)
	if err != nil || ok || existing.ID != created.ID || existing.Aisle != "8" {
		t.Fatal(existing, ok, err)
	}
	lookup.Match = match.Where(p.Aisle.Eq("9"))
	if _, ok, err := inv.Placements.FindOrCreate(ctx, records, lookup); ok || !errors.Is(err, sql.ErrNoRows) {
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
	db.pool.SetMaxOpenConns(2)
	a, err := db.pool.Conn(ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer testcases.Close(t, a)
	b, err := db.pool.Conn(ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer testcases.Close(t, b)
	c := inv.Categories
	type result struct {
		err     error
		row     inv.Category
		created bool
	}
	ready := make(chan struct{})
	results := make(chan result, 2)
	for _, conn := range []*sql.Conn{a, b} {
		go func() {
			<-ready
			row, created, err := inv.Categories.FindOrCreate(ctx, sqlite.Wrap(conn), record.Lookup[inv.Category]{Match: c.Where(c.Name.Eq("New").And(c.ParentID.IsNull()))})
			results <- result{row: row, created: created, err: err}
		}()
	}
	close(ready)
	x, y := <-results, <-results
	if x.err != nil || y.err != nil || x.created == y.created || x.row.ID != y.row.ID || x.row.Name != "New" || y.row.ParentID != nil {
		t.Fatal(x, y)
	}
}

func TestWarehouseWrites(t *testing.T) {
	t.Parallel()
	for _, key := range []inv.Warehouse{{}, {Region: "US", Code: "B"}} {
		t.Run("draft"+key.Region, func(t *testing.T) { checkWarehouseWrites(t, key) })
	}
}

func checkWarehouseWrites(t *testing.T, key inv.Warehouse) {
	ctx, db := catalog(t)
	p := inv.Placements
	wh := inv.Warehouse{Region: "ca", Code: "A"}
	placements := inv.Warehouses.Placements.For(&wh)
	wh.Code = "B"
	draft := p.New()
	draft.ProductID, draft.Aisle = 3, "5"
	if _, err := placements.Update(ctx, db, draft, p.Aisle.Set("1")); err == nil {
		t.Fatal("updated a draft")
	}
	if _, err := placements.Save(ctx, db, inv.Placement{}); err == nil {
		t.Fatal("saved an untracked value")
	}
	// Either leave the draft keys blank or supply another valid parent.
	draft.Region, draft.WarehouseCode = key.Region, key.Code
	saved, err := placements.Save(ctx, db, draft)
	if err != nil || saved.Region != "ca" || saved.WarehouseCode != "A" || draft.Region != key.Region || draft.WarehouseCode != key.Code {
		t.Fatal(saved, err)
	}
	// Parent NOCASE collation must hold for the write, including the
	// unchanged refresh, even when the stored child spelling differs.
	upper := inv.Warehouses.Placements.For(&inv.Warehouse{Region: "CA", Code: "A"})
	saved.Aisle = "6"
	updated, err := upper.Save(ctx, db, saved)
	if err != nil || updated.Aisle != "6" || p.Changes(updated).Any() {
		t.Fatal(updated, err)
	}
	if _, err := upper.Save(ctx, db, updated); err != nil {
		t.Fatal(err)
	}
	updated.WarehouseCode = "B"
	if _, err := upper.Save(ctx, db, updated); err == nil {
		t.Fatal("reassigned owner")
	}
	if _, err := inv.Warehouses.Placements.For(&wh).Save(ctx, db, saved); !errors.Is(err, sql.ErrNoRows) {
		t.Fatal(err)
	}
}
