package sqlite

import (
	"database/sql"
	"errors"
	"path/filepath"
	"strings"
	"testing"

	"github.com/mbriggs/grail/examples/sqlite/inventory"
	"github.com/mbriggs/grail/internal/testcases"
	"github.com/mbriggs/grail/record"
	"github.com/mbriggs/grail/record/sqlite"
)

func TestProductEditIdentity(t *testing.T) {
	t.Parallel()
	ctx := t.Context()
	db, err := Open(ctx, filepath.Join(t.TempDir(), "shop.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer testcases.Close(t, db)
	input := inventory.ProductInput{Name: "Tea", InventoryCount: 2}
	tea, err := input.Create(ctx, db)
	if err != nil {
		t.Fatal(err)
	}
	other, err := (inventory.ProductInput{Name: "Coffee"}).Create(ctx, db)
	if err != nil {
		t.Fatal(err)
	}
	input.InventoryCount = 3
	redirected := tea
	redirected.ID = other.ID
	if _, updateErr := input.Update(ctx, db, redirected); updateErr == nil || !strings.Contains(updateErr.Error(), "edited primary key") {
		t.Fatal("edited another product's row", updateErr)
	}
	saved, err := input.Update(ctx, db, tea)
	if err != nil || saved.ID != tea.ID || saved.LockVersion != 1 || saved.InventoryCount != 3 {
		t.Fatal("edit lost the original key", saved, err)
	}
	tea.LockVersion = saved.LockVersion
	for _, count := range []int64{2, 4} {
		input.InventoryCount = count
		if _, updateErr := input.Update(ctx, db, tea); !errors.Is(updateErr, record.ErrStale) {
			t.Fatalf("forged version with count %d: %v", count, updateErr)
		}
	}
	proposal := saved
	proposal.InventoryCount = 10
	draft := inventory.Products.New()
	draft.Name = "Draft"
	for _, row := range []inventory.Product{draft, {ID: other.ID, Name: "Coffee"}, proposal} {
		if _, updateStockErr := UpdateStock(ctx, db, row, 10); updateStockErr == nil {
			t.Fatal("accepted invalid stock baseline", row)
		}
	}
	rows, err := inventory.Products.Order(inventory.Products.ID.Asc()).All(ctx, db)
	if err != nil || len(rows) != 2 || inventory.Products.Diff(&saved, &rows[0]).Any() || inventory.Products.Diff(&other, &rows[1]).Any() {
		t.Fatal(rows, err)
	}
	var n int
	if err := record.ScanRow(t.Context(), db, "SELECT count(*) FROM grail_cable_messages", nil, &n); err != nil || n != 0 {
		t.Fatal(n, err)
	}
}

func TestProductFile(t *testing.T) {
	t.Parallel()
	ctx := t.Context()
	file := filepath.Join(t.TempDir(), "shop ?#.sqlite")
	open := func() *sqlite.Pool {
		db, err := Open(ctx, file)
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { testcases.Close(t, db) })
		var limit int
		if err := record.ScanRow(ctx, db, "PRAGMA journal_size_limit", nil, &limit); err != nil || limit != 64<<20 {
			t.Fatalf("retained journal limit = %d, %v", limit, err)
		}
		return db
	}
	a := open()
	input := inventory.ProductInput{Name: " Tea ", InventoryCount: 3}
	if _, err := (inventory.ProductInput{}).Create(ctx, a); err == nil {
		t.Fatal("accepted blank name")
	}
	p, err := input.Create(ctx, a)
	if err != nil || p.Name != "Tea" || p.ID == 0 || p.LockVersion != 0 || p.CreatedAt.IsZero() {
		t.Fatal(p, err)
	}
	same, err := input.Update(ctx, a, p)
	if err != nil || same.LockVersion != 0 || !same.UpdatedAt.Equal(p.UpdatedAt) {
		t.Fatal(same, err)
	}
	b := open()
	original, err := inventory.Products.Find(ctx, b, p.ID)
	if err != nil {
		t.Fatal(err)
	}
	input.InventoryCount = 7
	edited, err := input.Update(ctx, a, p)
	if err != nil || edited.LockVersion != 1 || edited.InventoryCount != 7 {
		t.Fatal(edited, err)
	}
	if _, updateErr := input.Update(ctx, b, original); !errors.Is(updateErr, record.ErrStale) {
		t.Fatal(updateErr)
	}
	if _, destroyErr := inventory.Products.Destroy(ctx, b, original.ID, original.LockVersion); !errors.Is(destroyErr, record.ErrStale) {
		t.Fatal(destroyErr)
	}
	tx, err := b.SQLitePool().BeginTx(ctx, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer testcases.Rollback(t, tx)
	records := sqlite.Wrap(tx)
	if _, err := inventory.Products.Destroy(ctx, records, edited.ID, edited.LockVersion); err != nil {
		t.Fatal(err)
	}
	if _, err := inventory.Products.Find(ctx, records, p.ID); !errors.Is(err, sql.ErrNoRows) {
		t.Fatal(err)
	}
	if got, err := inventory.Products.Find(ctx, a, p.ID); err != nil || got.InventoryCount != 7 {
		t.Fatal(got, err)
	}
	if err := tx.Rollback(); err != nil {
		t.Fatal(err)
	}
	if err := a.Close(); err != nil {
		t.Fatal(err)
	}
	if err := b.Close(); err != nil {
		t.Fatal(err)
	}
	c := open()
	if _, err := inventory.Products.Destroy(ctx, c, edited.ID, edited.LockVersion); err != nil {
		t.Fatal(err)
	}
	if _, err := inventory.Products.Find(ctx, c, p.ID); !errors.Is(err, sql.ErrNoRows) {
		t.Fatal(err)
	}
}

// Include database/sql decoding and a real SQLite UPDATE RETURNING in each
// iteration. Both paths write a single field and check the lock version.
func BenchmarkProductSave(b *testing.B) {
	db, err := Open(b.Context(), filepath.Join(b.TempDir(), "shop.db"))
	if err != nil {
		b.Fatal(err)
	}
	defer testcases.Close(b, db)
	tx, err := db.SQLitePool().BeginTx(b.Context(), nil)
	if err != nil {
		b.Fatal(err)
	}
	defer testcases.Rollback(b, tx)
	records := sqlite.Wrap(tx)
	p := inventory.Products
	for _, mode := range []string{"assign", "save"} {
		b.Run(mode, func(b *testing.B) {
			ctx := b.Context()
			row, err := p.Create(ctx, records, p.Name.Set(mode), p.InventoryCount.Set(0))
			if err != nil {
				b.Fatal(err)
			}
			b.ReportAllocs()
			for b.Loop() {
				row.InventoryCount++
				if mode == "assign" {
					row, err = p.Update(ctx, records, row.ID, row.LockVersion, p.InventoryCount.Set(row.InventoryCount))
				} else {
					row, err = p.Save(ctx, records, row)
				}
				if err != nil {
					b.Fatal(err)
				}
			}
			if row.LockVersion != int64(b.N) || row.InventoryCount != int64(b.N) {
				b.Fatal(row)
			}
		})
	}
}

func TestSaveAfterRollback(t *testing.T) {
	ctx := t.Context()
	db, err := Open(ctx, filepath.Join(t.TempDir(), "rollback.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer testcases.Close(t, db)
	p := inventory.Products
	draft := p.New()
	draft.Name = "Tea"
	original, err := p.Save(ctx, db, draft)
	if err != nil {
		t.Fatal(err)
	}
	tx, err := db.SQLitePool().BeginTx(ctx, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer testcases.Rollback(t, tx)
	records := sqlite.Wrap(tx)
	proposal := original
	proposal.InventoryCount = 3
	transient, err := p.Save(ctx, records, proposal)
	if err != nil || transient.LockVersion != 1 {
		t.Fatal(transient, err)
	}
	if rollbackErr := tx.Rollback(); rollbackErr != nil {
		t.Fatal(rollbackErr)
	}
	if _, saveErr := p.Save(ctx, db, transient); !errors.Is(saveErr, record.ErrStale) {
		t.Fatal("rolled back version still current", saveErr)
	}
	retry, err := p.Save(ctx, db, proposal)
	if err != nil || retry.InventoryCount != 3 || retry.LockVersion != 1 || original.InventoryCount != 0 {
		t.Fatal(original, retry, err)
	}
}
