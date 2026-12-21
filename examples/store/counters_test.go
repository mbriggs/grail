package main

import (
	"database/sql"
	"errors"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"
	inv "github.com/mbriggs/grail/examples/store/inventory"
	"github.com/mbriggs/grail/internal/testcases"
	"github.com/mbriggs/grail/record"
	"github.com/mbriggs/grail/record/pg"
)

func TestProductCounters(t *testing.T) {
	t.Parallel()
	ctx, db := t.Context(), storeDB(t)
	records := pg.Wrap(db)
	p := inv.Products
	old, err := inv.Products.Create(ctx, records, p.Name.Set("Tea"))
	check(t, err)
	_, err = db.Exec(ctx, "ALTER TABLE products ADD COLUMN future text")
	check(t, err)
	add := record.Add(p.InventoryCount, 3)
	saved, err := inv.Products.UpdateCounters(ctx, records, old.ID, add)
	check(t, err)
	if saved.LockVersion != 1 || saved.InventoryCount != 3 || !old.UpdatedAt.Equal(saved.UpdatedAt) {
		t.Fatal(saved)
	}
	stamp := time.Unix(1700000000, 0)
	saved, err = inv.Products.UpdateCounters(ctx, records, old.ID, record.Add(p.InventoryCount, -1), record.TouchAt(p.UpdatedAt, stamp))
	check(t, err)
	if saved.LockVersion != 2 || saved.InventoryCount != 2 || !saved.UpdatedAt.Equal(stamp) {
		t.Fatal(saved)
	}
	if _, err := inv.Products.Update(ctx, records, old.ID, old.LockVersion, p.Name.Set("stale")); !errors.Is(err, record.ErrStale) {
		t.Fatal(err)
	}
	if _, err := inv.Products.UpdateCounters(ctx, records, -1, add); !errors.Is(err, sql.ErrNoRows) {
		t.Fatal(err)
	}
	if rows, err := inv.Products.UpdateCountersWhere(ctx, records, p.Where(p.LockVersion.Eq(0)), add); err != nil || len(rows) != 0 {
		t.Fatal(rows, err)
	}
}

func TestConcurrentStockReservation(t *testing.T) {
	t.Parallel()
	ctx, db := t.Context(), storeDB(t)
	records := pg.Wrap(db)
	p := inv.Products
	product, err := inv.Products.Create(ctx, records, p.Name.Set("Tea"), p.InventoryCount.Set(10))
	check(t, err)
	other, err := pgx.ConnectConfig(ctx, db.Config().Copy())
	check(t, err)
	defer testcases.CloseContext(t, other)
	if _, ok, reserveStockErr := inv.ReserveStock(ctx, records, product.ID, -1); ok || reserveStockErr == nil {
		t.Fatal(ok, reserveStockErr)
	}
	start := make(chan struct{})
	type result struct {
		err   error
		saved inv.Product
		ok    bool
	}
	done := make(chan result, 2)
	for _, conn := range []*pgx.Conn{db, other} {
		go func() {
			<-start
			row, ok, reserveStockErr := inv.ReserveStock(ctx, pg.Wrap(conn), product.ID, 7)
			done <- result{saved: row, ok: ok, err: reserveStockErr}
		}()
	}
	close(start)
	a, b := <-done, <-done
	check(t, a.err)
	check(t, b.err)
	if a.ok == b.ok {
		t.Fatal(a, b)
	}
	if !a.ok {
		a = b
	}
	if a.saved.InventoryCount != 3 || a.saved.LockVersion != 1 {
		t.Fatal(a)
	}
	saved, err := inv.Products.Find(ctx, records, product.ID)
	check(t, err)
	if saved.InventoryCount != 3 || saved.LockVersion != 1 {
		t.Fatal(saved)
	}
}
