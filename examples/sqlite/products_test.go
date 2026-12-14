package sqlite

import (
	"database/sql"
	"errors"
	"path/filepath"
	"testing"

	"grail/examples/sqlite/inventory"
	"grail/record"
)

func TestProductFile(t *testing.T) {
	t.Parallel()
	ctx := t.Context()
	file := filepath.Join(t.TempDir(), "shop ?#.sqlite")
	open := func() *sql.DB {
		db, err := Open(ctx, file)
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { db.Close() })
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
	if _, err := input.Update(ctx, b, original); !errors.Is(err, record.ErrStale) {
		t.Fatal(err)
	}
	if _, err := inventory.Products.Destroy(ctx, b, original.ID, original.LockVersion); !errors.Is(err, record.ErrStale) {
		t.Fatal(err)
	}
	tx, err := b.BeginTx(ctx, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer tx.Rollback()
	if _, err := inventory.Products.Destroy(ctx, tx, edited.ID, edited.LockVersion); err != nil {
		t.Fatal(err)
	}
	if _, err := inventory.Products.Find(ctx, tx, p.ID); !errors.Is(err, sql.ErrNoRows) {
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
