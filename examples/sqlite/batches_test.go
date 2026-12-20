package sqlite

import (
	"context"
	"errors"
	"slices"
	"testing"

	"github.com/mbriggs/grail/arel"
	inv "github.com/mbriggs/grail/examples/sqlite/inventory"
	"github.com/mbriggs/grail/internal/errtree"
	record "github.com/mbriggs/grail/record/core"
	"github.com/mbriggs/grail/record/sqlite"
)

func TestWarehouseCursor(t *testing.T) {
	t.Parallel()
	ctx, db := catalog(t)
	w := inv.Warehouses
	_, err := db.ExecContext(ctx, "insert into warehouses values ('ca','C'),('us','A'),('mx','Z')")
	if err != nil {
		t.Fatal(err)
	}
	var got []string
	walk := func(row *inv.Warehouse) error {
		got = append(got, row.Region+row.Code)
		row.Region = "ZZ"
		return nil
	}
	opts := record.BatchOptions[inv.Warehouse]{Size: 1, Order: []arel.Order[*inv.Warehouse]{w.Region.Asc(), w.Code.Desc()}, Start: &inv.Warehouse{Region: "ca", Code: "B"}, Finish: &inv.Warehouse{Region: "Us", Code: "B"}}
	if err := w.As("warehouse").FindEach(ctx, db, opts, walk); err != nil || !slices.Equal(got, []string{"CAB", "CAA", "mxZ", "USB"}) {
		t.Fatal(got, err)
	}
	got = nil
	db.binds = nil
	if err := w.Offset(1).Limit(4).FindEach(ctx, db, record.BatchOptions[inv.Warehouse]{Size: 2}, walk); err != nil || !slices.Equal(got, []string{"CAB", "caC", "mxZ", "usA"}) || len(db.binds) != 2 {
		t.Fatal(got, db.binds, err)
	}
}

func TestSQLiteBatchScope(t *testing.T) {
	t.Parallel()
	ctx, db := catalog(t)
	p, c := inv.Products, inv.Categories
	var ids []int64
	err := sqlite.RelationOf(c).Preload(c.Products.Preload(p.Category)).FindEach(ctx, db, record.BatchOptions[inv.Category]{Size: 2, Order: []arel.Order[*inv.Category]{c.Name.Desc()}}, func(row *inv.Category) error {
		ids = append(ids, row.ID)
		for _, prod := range row.Products {
			if prod.Category != row {
				t.Fatal("lost inverse")
			}
		}
		return nil
	})
	if err != nil || !slices.Equal(ids, []int64{2, 1, 3}) {
		t.Fatal(ids, err)
	}
	ids = nil
	err = c.Products.For(&inv.Category{ID: 2}).FindInBatches(ctx, db, record.BatchOptions[inv.Product]{Size: 1}, func(page []inv.Product) error {
		ids = append(ids, page[0].ID)
		_, execErr := db.ExecContext(ctx, "delete from placements where product_id=?", page[0].ID)
		if execErr != nil {
			return execErr
		}
		_, execErr = db.ExecContext(ctx, "delete from products where id=?", page[0].ID)
		return execErr
	})
	if err != nil || !slices.Equal(ids, []int64{1, 2}) {
		t.Fatal(ids, err)
	}
}

func TestBatchErrors(t *testing.T) {
	t.Parallel()
	ctx, db := catalog(t)
	p := inv.Products
	visit := func(row *inv.Product) error { t.Fatal("unexpected visit"); return nil }
	for _, order := range [][]arel.Order[*inv.Product]{{p.Name.Asc()}, {p.CategoryID.Asc(), p.ID.Asc()}, {p.ID.Desc(), p.ID.Asc()}, {arel.SQLiteTextColumn[*inv.Product](p.Name.Name()).Lower().Asc(), p.ID.Asc()}, {p.CreatedAt.Asc(), p.ID.Asc()}} {
		if err := p.FindEach(ctx, db, record.BatchOptions[inv.Product]{Order: order}, visit); err == nil {
			t.Fatal("unsafe order")
		}
	}
	opts := record.BatchOptions[inv.Product]{Size: 2}
	if p.Order(p.Name.Asc()).FindEach(ctx, db, opts, visit) == nil || p.Join(arel.Cross[*inv.Product](inv.Categories)).FindEach(ctx, db, opts, visit) == nil {
		t.Fatal("unsafe scope")
	}
	if err := p.Limit(0).FindEach(ctx, db, opts, visit); err != nil || len(db.binds) != 0 {
		t.Fatal(db.binds, err)
	}
	stop := errors.New("done")
	if err := p.FindEach(ctx, db, opts, func(*inv.Product) error { return stop }); !errtree.Exact(err, stop) || len(db.binds) != 1 {
		t.Fatal(db.binds, err)
	}
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()
	n := 0
	err := p.FindEach(ctx, db, opts, func(*inv.Product) error { n++; cancel(); return nil })
	if !errors.Is(err, context.Canceled) || n != 1 {
		t.Fatal(n, err)
	}
}

func TestWarehouseBatchDelete(t *testing.T) {
	t.Parallel()
	for _, ranges := range []bool{false, true} {
		ctx, db := catalog(t)
		_, err := db.ExecContext(ctx, "DELETE FROM placements; INSERT INTO warehouses VALUES ('us','A'), ('mx','Z')")
		if err != nil {
			t.Fatal(err)
		}
		w := inv.Warehouses
		opts := record.BatchOptions[inv.Warehouse]{Size: 2, UseRanges: ranges, Order: []arel.Order[*inv.Warehouse]{w.Region.Asc(), w.Code.Desc()}, Finish: &inv.Warehouse{Region: "us", Code: "B"}}
		var counts []int64
		err = w.Offset(1).InBatches(ctx, db, opts, func(page sqlite.Collection[inv.Warehouse]) error {
			n, deleteAllErr := page.DeleteAll(ctx, db)
			counts = append(counts, n)
			return deleteAllErr
		})
		if err != nil || !slices.Equal(counts, []int64{2, 1}) {
			t.Fatal(ranges, counts, err)
		}
		rows, err := w.Order(w.Region.Asc()).All(ctx, db)
		if err != nil || len(rows) != 2 || rows[0].Code != "B" || rows[1].Code != "A" {
			t.Fatal(ranges, rows, err)
		}
	}
}

func TestBatchUpdate(t *testing.T) {
	t.Parallel()
	ctx, db := catalog(t)
	p := inv.Products
	for _, q := range []sqlite.Relation[inv.Product]{sqlite.RelationOf(p), sqlite.RelationOf(p.Where(p.ID.Gt(0)).Limit(1)), sqlite.RelationOf(p.Where(p.ID.Gt(0)).Order(p.ID.Desc()))} {
		if _, err := q.UpdateAll(ctx, db, p.InventoryCount.Set(0)); err == nil {
			t.Fatal("unsafe update")
		}
		if _, err := q.DeleteAll(ctx, db); err == nil {
			t.Fatal("unsafe delete")
		}
	}
	opts := record.BatchOptions[inv.Product]{Size: 1}
	if err := p.InBatches(ctx, db, opts, nil); err == nil {
		t.Fatal("missing visitor")
	}
	var pages []sqlite.Relation[inv.Product]
	stop := errors.New("stop")
	err := sqlite.RelationOf(p).Preload(p.Category).InBatches(ctx, db, opts, func(page sqlite.Relation[inv.Product]) error {
		pages = append(pages, page)
		if len(pages) == 2 {
			return stop
		}
		return nil
	})
	if !errors.Is(err, stop) || len(pages) != 2 || len(db.binds) != 2 {
		t.Fatal(err, db.binds)
	}
	for i, page := range pages {
		n, err := page.UpdateAll(ctx, db, p.InventoryCount.Set(int64(i+10)))
		if err != nil || n != 1 {
			t.Fatal(n, err)
		}
		rows, err := page.All(ctx, db)
		if err != nil || len(rows) != 1 || rows[0].ID != int64(i+1) || rows[0].InventoryCount != int64(i+10) || rows[0].Category == nil {
			t.Fatal(rows, err)
		}
	}
}

func TestBatchParameterBudget(t *testing.T) {
	t.Parallel()
	_, db := catalog(t)
	// This exercises SQLite's actual bind limit under race and coverage
	// instrumentation. Use the suite timeout for the large delete.
	ctx := t.Context()
	_, err := db.ExecContext(ctx, `WITH RECURSIVE seq(n) AS (
 SELECT 1 UNION ALL SELECT n+1 FROM seq WHERE n<16385
 ) INSERT INTO warehouses SELECT 'GB',printf('%05d',n) FROM seq`)
	if err != nil {
		t.Fatal(err)
	}
	w := inv.Warehouses
	var counts []int64
	scope := w.Where(w.Region.Eq("gb")).Offset(1).Limit(16383)
	err = scope.InBatches(ctx, db, record.BatchOptions[inv.Warehouse]{Size: 20000}, func(page sqlite.Collection[inv.Warehouse]) error {
		n, deleteAllErr := page.DeleteAll(ctx, db)
		counts = append(counts, n)
		return deleteAllErr
	})
	if err != nil {
		t.Fatal(err)
	}
	left, err := w.Where(w.Region.Eq("gb")).Order(w.Code.Asc()).All(ctx, db)
	var total int64
	for _, count := range counts {
		if count < 1 || 2*count+1 > 32766 {
			t.Fatal(counts)
		}
		total += count
	}
	if err != nil || total != 16383 || len(left) != 2 || left[0].Code != "00001" || left[1].Code != "16385" {
		t.Fatal(counts, len(left), err)
	}
}

func TestRangeParameterBudget(t *testing.T) {
	t.Parallel()
	ctx, db := catalog(t)
	w := inv.Warehouses
	// A probe needs only LIMIT and OFFSET. The actual first page after
	// skipping a row needs two inclusive bounds, each with two parameters.
	regions := make([]string, 32766-3)
	regions[0] = "ca"
	opts := record.BatchOptions[inv.Warehouse]{Size: 2, UseRanges: true}
	err := w.Where(w.Region.In(regions...)).Offset(1).Limit(2).InBatches(ctx, db, opts, func(sqlite.Collection[inv.Warehouse]) error {
		t.Fatal("visitor received an unexecutable range")
		return nil
	})
	if err == nil || len(db.binds) != 0 {
		t.Fatalf("queried before checking range capacity: %v, %v", db.binds, err)
	}
}
