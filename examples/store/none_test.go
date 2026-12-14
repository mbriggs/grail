package main

import (
	"testing"

	"github.com/jackc/pgx/v5"
	inv "grail/examples/store/inventory"
	"grail/record"
)

func TestEmptyStockScope(t *testing.T) {
	t.Parallel()
	ctx := t.Context()
	p := inv.Products
	q := p.None().Where(p.InventoryCount.Eq(0)).Preload(p.Subscribers)
	if _, err := q.FindMany(ctx, nil, inv.Products.Key(1)); err != pgx.ErrNoRows {
		t.Fatal(err)
	}
	if ok, err := q.Limit(1).Contains(ctx, nil, inv.Product{ID: 1}); err != nil || ok {
		t.Fatal(ok, err)
	}
	if err := q.FindEach(ctx, nil, record.BatchOptions[inv.Product]{}, func(*inv.Product) error { t.Fatal("unexpected product"); return nil }); err != nil {
		t.Fatal(err)
	}
	if rows, err := inv.Products.TouchWhere(ctx, nil, q); err != nil || len(rows) != 0 {
		t.Fatal(rows, err)
	}
	if rows, err := inv.Products.UpdateCountersWhere(ctx, nil, q, record.Add(p.InventoryCount, 1)); err != nil || len(rows) != 0 {
		t.Fatal(rows, err)
	}
}
