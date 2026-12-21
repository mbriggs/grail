package sqlite

import (
	"errors"
	"testing"
	"time"

	"github.com/mbriggs/grail/arel"
	inv "github.com/mbriggs/grail/examples/sqlite/inventory"
	"github.com/mbriggs/grail/internal/testcases"
	"github.com/mbriggs/grail/record"
	"github.com/mbriggs/grail/record/sqlite"
)

func TestAssignAisles(t *testing.T) {
	t.Parallel()
	ctx, db := catalog(t)
	wh := inv.Warehouse{Region: "CA", Code: "A"}
	aisles := map[int64]string{1: " 7 ", 3: "9"}
	if err := AssignAisles(ctx, db.DB, wh, aisles); err != nil {
		t.Fatal(err)
	}
	p := inv.Placements
	check := func() {
		rows, err := inv.Warehouses.Placements.For(&wh).Order(p.ProductID.Asc()).All(ctx, db)
		if err != nil || len(rows) != 3 || rows[0].ID != 1 || rows[0].Region != "ca" || rows[0].Aisle != "7" || rows[1].Aisle != "2" || rows[2].Aisle != "9" {
			t.Fatal(rows, err)
		}
	}
	check()
	_, err := db.ExecContext(ctx, `WITH RECURSIVE ids(n) AS (VALUES(4) UNION ALL SELECT n+1 FROM ids WHERE n<449)
 INSERT INTO products(id,name,inventory_count) SELECT n,'tea',0 FROM ids`)
	if err != nil {
		t.Fatal(err)
	}
	for id := int64(1); id <= 450; id++ {
		aisles[id] = "10"
	}
	if assignAislesErr := AssignAisles(ctx, db.DB, wh, aisles); assignAislesErr == nil {
		t.Fatal("missing product in second page")
	}
	check()
	// Repair the missing reference and replay exactly the same import.
	if _, execErr := db.ExecContext(ctx, "INSERT INTO products(id,name,inventory_count) VALUES(450,'tea',0)"); execErr != nil {
		t.Fatal(execErr)
	}
	// RAISE(IGNORE) skips a row without returning a statement error.
	// Reject a short page even after 449 writes in the preceding page.
	for _, event := range []string{"INSERT ON placements WHEN NEW.product_id=450", "UPDATE ON placements WHEN NEW.product_id=2"} {
		if _, execErr := db.ExecContext(ctx, "CREATE TRIGGER skip BEFORE "+event+" BEGIN SELECT RAISE(IGNORE); END"); execErr != nil {
			t.Fatal(execErr)
		}
		if assignAislesErr := AssignAisles(ctx, db.DB, wh, aisles); assignAislesErr == nil {
			t.Fatal("committed incomplete import", event)
		}
		check()
		if _, execErr := db.ExecContext(ctx, "DROP TRIGGER skip"); execErr != nil {
			t.Fatal(execErr)
		}
	}
	// Replaying unchanged assignments also counts all 450 rows.
	for range 2 {
		if assignAislesErr := AssignAisles(ctx, db.DB, wh, aisles); assignAislesErr != nil {
			t.Fatal(assignAislesErr)
		}
	}
	n, err := inv.Warehouses.Placements.For(&wh).Where(inv.Placements.Aisle.Eq("10")).Count(ctx, db)
	if err != nil || n != 450 {
		t.Fatal(n, err)
	}
}

func TestRepeatedProductConflict(t *testing.T) {
	ctx, db := catalog(t)
	p := inv.Products
	at := time.Unix(123, 0).UTC()
	batch := []record.Row[inv.Product]{
		{p.ID.Set(3), p.Name.Set("Mug"), p.InventoryCount.Set(2)},
		{p.ID.Set(3), p.Name.Set("Mug"), p.InventoryCount.Set(3)},
	}
	rows, err := sqlite.Transaction(ctx, db.DB, func(tx *sqlite.Tx) ([]inv.Product, error) {
		rows, err := inv.Products.UpsertAll(ctx, tx, batch, record.UpsertOptions[inv.Product]{})
		if err != nil || len(rows) != 2 {
			return rows, err
		}
		_, err = p.Touch(ctx, tx, 3, rows[1].LockVersion, record.TouchOptions[inv.Product]{Time: &at})
		return rows, err
	})
	if err != nil || len(rows) != 2 {
		t.Fatal(rows, err)
	}
	got, err := inv.Products.Find(ctx, db, 3)
	if err != nil || got.LockVersion != 3 || got.InventoryCount != 3 || !got.UpdatedAt.Equal(at) {
		t.Fatal(got, err)
	}
}

func TestBulkSQLite(t *testing.T) {
	t.Parallel()
	ctx, db := catalog(t)
	p := inv.Products
	_, err := db.ExecContext(ctx, "ALTER TABLE products ADD COLUMN future TEXT; UPDATE products SET updated_at='2000-01-01 00:00:00' WHERE id=3")
	if err != nil {
		t.Fatal(err)
	}
	opts := record.UpsertOptions[inv.Product]{UpdateOnly: record.Targets[inv.Product]{p.CategoryID}}
	write := func(category record.Assignment[inv.Product]) inv.Product {
		input := []record.Row[inv.Product]{{p.ID.Set(3), p.Name.Set("changed"), p.InventoryCount.Set(7), category}}
		out, upsertAllErr := inv.Products.UpsertAll(ctx, db, input, opts)
		if upsertAllErr != nil || len(out) != 1 || out[0].Name != "Mug" || out[0].InventoryCount != 0 {
			t.Fatal(out, upsertAllErr)
		}
		return out[0]
	}
	same := write(p.CategoryID.Null())
	changed := write(p.CategoryID.Set(2))
	if same.UpdatedAt.Year() != 2000 || !changed.UpdatedAt.After(same.UpdatedAt) || changed.CategoryID == nil || *changed.CategoryID != 2 || changed.LockVersion != 2 || !same.CreatedAt.Equal(changed.CreatedAt) {
		t.Fatal(same, changed)
	}
	if len(db.binds) != 2 {
		t.Fatal(db.binds)
	}
	if _, destroyErr := inv.Products.Destroy(ctx, db, 3, 0); !errors.Is(destroyErr, record.ErrStale) {
		t.Fatal(destroyErr)
	}
	rows, err := inv.Products.InsertAll(ctx, db, []record.Row[inv.Product]{{p.ID.Set(3), p.Name.Set("conflict"), p.InventoryCount.Set(0)}, {p.InventoryCount.Set(8), p.ID.Set(4), p.Name.Set("New")}}, record.InsertOptions[inv.Product]{})
	if err != nil || len(rows) != 1 || rows[0].ID != 4 || rows[0].CreatedAt.Before(time.Date(2001, 1, 1, 0, 0, 0, 0, time.UTC)) {
		t.Fatal(rows, err)
	}
	w := inv.Warehouses
	whs, err := inv.Warehouses.UpsertAll(ctx, db, []record.Row[inv.Warehouse]{{w.Region.Set("ca"), w.Code.Set("A")}, {w.Region.Set("MX"), w.Code.Set("A")}}, record.UpsertOptions[inv.Warehouse]{})
	if err != nil || len(whs) != 1 || whs[0].Region != "MX" {
		t.Fatal(whs, err)
	}
}

func TestBulkProjection(t *testing.T) {
	t.Parallel()
	ctx, db := catalog(t)
	p := inv.Products
	input := []record.Row[inv.Product]{{p.ID.Set(3), p.Name.Set("changed"), p.InventoryCount.Set(4)}, {p.ID.Set(4), p.Name.Set("tea"), p.InventoryCount.Set(8)}}
	ins, err := inv.Products.BuildInsert(input, record.InsertOptions[inv.Product]{})
	if err != nil {
		t.Fatal(err)
	}
	ids, err := record.Scan(ctx, db, ins.Returning(arel.NumberOf(p.ID)), func(id *int64) []any { return []any{id} })
	if err != nil || len(ids) != 1 || ids[0] != 4 {
		t.Fatal(ids, err)
	}
	n, err := record.Exec(ctx, db, ins)
	if err != nil || n != 0 {
		t.Fatal(n, err)
	}
	up, err := inv.Products.BuildUpsert(input[:1], record.UpsertOptions[inv.Product]{UpdateOnly: record.Targets[inv.Product]{p.InventoryCount}})
	if err != nil {
		t.Fatal(err)
	}
	type summary struct {
		Name           string
		Count, Version int64
	}
	out, err := record.Scan(ctx, db, up.Returning(arel.TextColumn[*inv.Product](p.Name.Name()).Upper(), arel.NumberOf(p.InventoryCount), arel.NumberOf(p.LockVersion)), func(r *summary) []any { return []any{&r.Name, &r.Count, &r.Version} })
	if err != nil || len(out) != 1 || out[0] != (summary{"MUG", 4, 1}) {
		t.Fatal(out, err)
	}
}

func TestBulkProjectionRollback(t *testing.T) {
	t.Parallel()
	ctx, db := catalog(t)
	p := inv.Products
	stmt, err := inv.Products.BuildInsert([]record.Row[inv.Product]{{p.Name.Set("text"), p.InventoryCount.Set(1)}}, record.InsertOptions[inv.Product]{Strict: true})
	if err != nil {
		t.Fatal(err)
	}
	if _, scanErr := record.Scan[int64](ctx, db, stmt.Returning(arel.NumberOf(p.ID)), nil); scanErr == nil || len(db.binds) != 0 {
		t.Fatal("missing destinations must fail before execution", scanErr, db.binds)
	}
	scanned := false
	_, err = sqlite.Transaction(ctx, db.DB, func(tx *sqlite.Tx) ([]int64, error) {
		return record.Scan(ctx, tx, stmt.Returning(arel.ColumnOf(p.Name)), func(n *int64) []any {
			scanned = true
			return []any{n}
		})
	})
	if err == nil || !scanned {
		t.Fatal("expected decoding failure", err)
	}
	n, err := p.Count(ctx, db)
	if err != nil || n != 3 {
		t.Fatal(n, err)
	}
}

func TestScopedPlacements(t *testing.T) {
	t.Parallel()
	ctx, db := catalog(t)
	wh := inv.Warehouse{Region: "CA", Code: "A"}
	w, p := inv.Warehouses, inv.Placements
	scope := w.Placements.For(&wh)
	input := []record.Row[inv.Placement]{{p.ProductID.Set(3), p.WarehouseCode.Set("B"), p.Region.Set("US")}}
	// Change just one component of the composite owner. The untouched
	// region still comes from the association, even with US/B in the row.
	for name, source := range map[string]record.Relation[inv.Placement]{
		"where":    scope.Where(p.WarehouseCode.Eq("B")),
		"defaults": scope.CreateWith(p.WarehouseCode.Set("B")),
	} {
		tx, err := db.BeginTx(ctx, nil)
		if err != nil {
			t.Fatal(err)
		}
		inserted, err := p.InsertAll(ctx, sqlite.Wrap(tx), input, record.InsertOptions[inv.Placement]{CreateFrom: source.Where(p.Aisle.Eq("6")), Strict: true})
		if rollback := tx.Rollback(); rollback != nil {
			t.Fatal(rollback)
		}
		if err != nil || len(inserted) != 1 || inserted[0].Region != "CA" || inserted[0].WarehouseCode != "B" {
			t.Fatal(name, inserted, err)
		}
	}
	got, err := inv.Placements.InsertAll(ctx, db, input, record.InsertOptions[inv.Placement]{
		CreateFrom: scope.Where(p.Aisle.Eq("6")), Strict: true,
	})
	if err != nil || len(got) != 1 || got[0].Region != "CA" || got[0].WarehouseCode != "A" || got[0].Aisle != "6" {
		t.Fatal(got, err)
	}
	other := w.ProductsThroughPlacements.For(&wh)
	if _, err := inv.Products.BuildInsert([]record.Row[inv.Product]{{inv.Products.Name.Set("oops")}}, record.InsertOptions[inv.Product]{CreateFrom: other}); err == nil {
		t.Fatal("through scope accepted")
	}
	missing := inv.Products.Category.For(&inv.Product{})
	if _, err := inv.Categories.BuildUpsert([]record.Row[inv.Category]{{inv.Categories.Name.Set("oops")}}, record.UpsertOptions[inv.Category]{CreateFrom: missing}); err == nil {
		t.Fatal("incomplete key accepted")
	}
}

func TestConditionalStockUpsert(t *testing.T) {
	t.Parallel()
	ctx, db := catalog(t)
	p := inv.Products
	stamp := time.Date(2000, 1, 1, 0, 0, 0, 0, time.UTC)
	input := []record.Row[inv.Product]{{p.ID.Set(1), p.Name.Set("ignored"), p.InventoryCount.Set(3)}}
	opts := record.UpsertOptions[inv.Product]{
		UpdateSet:   record.Row[inv.Product]{arel.NumberOf(p.InventoryCount).SetExpr(arel.NumberOf(p.InventoryCount).AddExpr(arel.NumberOf(p.InventoryCount).Excluded())), p.UpdatedAt.Set(stamp)},
		UpdateWhere: []record.Predicate[inv.Product]{p.LockVersion.Eq(0)},
	}
	rows, err := inv.Products.UpsertAll(ctx, db, input, opts)
	if err != nil || len(rows) != 1 || rows[0].InventoryCount != 7 || rows[0].Name != "Green" || rows[0].LockVersion != 1 || !rows[0].UpdatedAt.Equal(stamp) {
		t.Fatal(rows, err)
	}
	rows, err = inv.Products.UpsertAll(ctx, db, input, opts)
	if err != nil || len(rows) != 0 {
		t.Fatal(rows, err)
	}
	got, err := inv.Products.Find(ctx, db, 1)
	if err != nil || got.LockVersion != 1 || got.InventoryCount != 7 {
		t.Fatal(got, err)
	}
	opts.UpdateSet = nil
	opts.UpdateOnly = record.Targets[inv.Product]{p.InventoryCount}
	opts.UpdateWhere = []record.Predicate[inv.Product]{arel.NumberOf(p.InventoryCount).Expr().IsDistinctFromExpr(arel.NumberOf(p.InventoryCount).Excluded())}
	rows, err = inv.Products.UpsertAll(ctx, db, input, opts)
	if err != nil || len(rows) != 1 || rows[0].LockVersion != 2 || rows[0].InventoryCount != 3 || !rows[0].UpdatedAt.After(stamp) {
		t.Fatal(rows, err)
	}
	rows, err = inv.Products.UpsertAll(ctx, db, input, opts)
	if err != nil || len(rows) != 0 {
		t.Fatal(rows, err)
	}
}

func TestTouchCatalogBatch(t *testing.T) {
	t.Parallel()
	ctx, db := catalog(t)
	p := inv.Products
	tx, err := db.BeginTx(ctx, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer testcases.Rollback(t, tx)
	stamp := time.Date(2020, 5, 1, 12, 0, 0, 0, time.FixedZone("catalog", 3600))
	rows, err := inv.Products.TouchWhere(ctx, sqlite.Wrap(tx), p.Where(p.ID.In(1, 3)), record.TouchOptions[inv.Product]{Time: &stamp})
	if err != nil || len(rows) != 2 {
		t.Fatal(rows, err)
	}
	for _, row := range rows {
		if row.LockVersion != 1 || !row.UpdatedAt.Equal(stamp) {
			t.Fatal(row)
		}
		if _, err := inv.Products.Update(ctx, sqlite.Wrap(tx), row.ID, 0, p.Name.Set("stale")); !errors.Is(err, record.ErrStale) {
			t.Fatal(err)
		}
	}
	if err := tx.Rollback(); err != nil {
		t.Fatal(err)
	}
	for _, row := range rows {
		saved, err := inv.Products.Find(ctx, db, row.ID)
		if err != nil || saved.LockVersion != 0 || saved.UpdatedAt.Equal(stamp) {
			t.Fatal(saved, err)
		}
	}
}

func TestPlacementTransfer(t *testing.T) {
	ctx, db := catalog(t)
	db.SetMaxOpenConns(2)
	other, err := db.Conn(ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer testcases.Close(t, other)
	p := inv.Placements
	scope := inv.Warehouses.Placements.For(&inv.Warehouse{Region: "CA", Code: "A"}).Where(p.ID.Eq(1))
	initial, err := scope.Sole(ctx, db)
	if err != nil || initial.Region != "ca" {
		t.Fatal(initial, err)
	}
	if n, updateAllErr := scope.UpdateAll(ctx, db, p.Aisle.Set("9")); updateAllErr != nil || n != 1 {
		t.Fatal(n, updateAllErr)
	}
	if _, updateErr := inv.Placements.Update(ctx, sqlite.Wrap(other), initial.ID, p.WarehouseCode.Set("B")); updateErr != nil {
		t.Fatal(updateErr)
	}
	if n, updateAllErr := scope.UpdateAll(ctx, db, p.Aisle.Set("8")); updateAllErr != nil || n != 0 {
		t.Fatal(n, updateAllErr)
	}
	if n, deleteAllErr := scope.DeleteAll(ctx, db); deleteAllErr != nil || n != 0 {
		t.Fatal(n, deleteAllErr)
	}
	saved, err := inv.Placements.Find(ctx, sqlite.Wrap(other), initial.ID)
	if err != nil || saved.Aisle != "9" || saved.WarehouseCode != "B" {
		t.Fatal(saved, err)
	}
}

// A global ID can still name a placement after it leaves the warehouse.
// Guard both owner columns, including the region's NOCASE comparison.
func TestPlacementImportAfterTransfer(t *testing.T) {
	ctx, db := catalog(t)
	db.SetMaxOpenConns(2)
	other, err := db.Conn(ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer testcases.Close(t, other)
	p := inv.Placements
	wh := inv.Warehouse{Region: "ca", Code: "A"}
	opts := record.UpsertOptions[inv.Placement]{
		CreateFrom:  inv.Warehouses.Placements.For(&wh),
		UpdateOnly:  record.Targets[inv.Placement]{p.Aisle},
		UpdateWhere: []record.Predicate[inv.Placement]{p.Region.Eq(wh.Region), p.WarehouseCode.Eq(wh.Code)},
	}
	input := []record.Row[inv.Placement]{
		{p.ID.Set(3), p.ProductID.Set(2), p.Aisle.Set("keep")},
		{p.ID.Set(1), p.ProductID.Set(1), p.Aisle.Set("moved")},
		{p.ID.Set(2), p.ProductID.Set(1), p.Aisle.Set("other region")},
	}
	// One row now shares the requested region, the other only its code.
	if _, execErr := other.ExecContext(ctx, "INSERT INTO warehouses VALUES ('US','A'); UPDATE placements SET warehouse_code='A' WHERE id=2"); execErr != nil {
		t.Fatal(execErr)
	}
	if _, updateErr := inv.Placements.Update(ctx, sqlite.Wrap(other), 1, p.WarehouseCode.Set("B")); updateErr != nil {
		t.Fatal(updateErr)
	}
	// A correct count is required before the transaction can commit.
	_, err = sqlite.Transaction(ctx, db.DB, func(tx *sqlite.Tx) (int, error) {
		rows, upsertAllErr := inv.Placements.UpsertAll(ctx, tx, input, opts)
		if upsertAllErr != nil {
			return 0, upsertAllErr
		}
		if len(rows) != 1 || rows[0].ID != 3 || rows[0].Aisle != "keep" {
			t.Errorf("unexpected RETURNING: %v", rows)
		}
		if len(rows) != len(input) {
			return 0, record.ErrStale
		}
		return len(rows), nil
	})
	if !errors.Is(err, record.ErrStale) {
		t.Fatal("expected transfer rejection", err)
	}
	kept, err := inv.Placements.Find(ctx, sqlite.Wrap(other), 3)
	if err != nil || kept.Aisle != "2" {
		t.Fatal(kept, err)
	}
	// Import by (product, region, code) instead. Product 1 now needs a
	// new placement in A, independent of the transferred row in B.
	if assignAislesErr := AssignAisles(ctx, db.DB, wh, map[int64]string{1: "new", 2: "changed"}); assignAislesErr != nil {
		t.Fatal(assignAislesErr)
	}
	moved, err := inv.Placements.Find(ctx, sqlite.Wrap(other), 1)
	if err != nil || moved.WarehouseCode != "B" || moved.Aisle != "4" {
		t.Fatal(moved, err)
	}
	got, err := inv.Warehouses.Placements.For(&wh).Order(p.ProductID.Asc()).All(ctx, sqlite.Wrap(other))
	if err != nil || len(got) != 2 || got[0].ID == 1 || got[0].Aisle != "new" || got[1].ID != 3 || got[1].Aisle != "changed" {
		t.Fatal(got, err)
	}
}

func TestScopedPlacementBinds(t *testing.T) {
	t.Parallel()
	ctx, db := catalog(t)
	w, p := inv.Warehouses, inv.Placements
	scope := w.Placements.For(&inv.Warehouse{Region: "CA", Code: "A"})
	rows := []record.Row[inv.Placement]{
		{p.ProductID.Set(1), p.Aisle.Set("7")},
		{p.Aisle.Set("9"), p.ProductID.Set(1)},
	}
	got, err := p.UpsertAll(ctx, db, rows, record.UpsertOptions[inv.Placement]{CreateFrom: scope, UniqueIndex: "product_at_warehouse"})
	if err != nil || len(got) != 2 || got[0].ID != 1 || got[1].ID != 1 {
		t.Fatal(got, err)
	}
	// Two warehouse columns once, plus two input columns per placement.
	if len(db.binds) != 1 || db.binds[0] != 6 {
		t.Fatal(db.binds)
	}
	final, err := p.Find(ctx, db, 1)
	if err != nil || final.Aisle != "9" {
		t.Fatal(final, err)
	}
}
