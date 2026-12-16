package main

import (
	"context"
	"os"
	"testing"

	"example.com/shop/domain"

	"github.com/jackc/pgx/v5"
	"github.com/mbriggs/grail/job"
	"github.com/mbriggs/grail/mailer/deliveries"
	"github.com/mbriggs/grail/record"
)

func TestUpgrade(t *testing.T) {
	ctx := t.Context()
	db, err := pgx.Connect(ctx, os.Getenv("DATABASE_URL"))
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close(ctx)
	const receipts job.Queue[string] = "shop.receipts"
	const q job.Queue[string] = "shop.print"
	if os.Getenv("SHOP_STAGE") == "enqueue" {
		if err := record.TransactionFunc(ctx, db, func(tx pgx.Tx) error {
			if _, err := domain.Products.Create(ctx, tx, domain.Products.Name.Set("Coffee"), domain.Products.InventoryCount.Set(4)); err != nil {
				return err
			}
			if err := receipts.Enqueue(ctx, tx, "Coffee"); err != nil {
				return err
			}
			return q.Enqueue(ctx, tx, "Tea")
		}); err != nil {
			t.Fatal(err)
		}
		ok, err := receipts.WorkOneTx(ctx, db, func(ctx context.Context, tx pgx.Tx, id int64, name string) error {
			return deliveries.Capture(ctx, tx, id, receipt(name))
		})
		if !ok || err != nil {
			t.Fatal(ok, err)
		}
		return
	}
	captured, err := deliveries.All(ctx, db)
	checkReceipt(t, captured, err)
	var saved int
	if err := db.QueryRow(ctx, "SELECT inventory_count FROM products WHERE name='Coffee'").Scan(&saved); err != nil || saved != 4 {
		t.Fatal(saved, err)
	}
	deliver := func(ctx context.Context, tx pgx.Tx, _ int64, name string) error {
		_, err := domain.Products.Create(ctx, tx, domain.Products.Name.Set(name), domain.Products.InventoryCount.Set(1))
		return err
	}
	for _, want := range []bool{true, false} {
		if worked, err := q.WorkOneTx(ctx, db, deliver); err != nil || worked != want {
			t.Fatal(worked, err)
		}
	}
	var n int
	if err := db.QueryRow(ctx, "SELECT count(*) FROM products WHERE name='Tea'").Scan(&n); err != nil || n != 1 {
		t.Fatal(n, err)
	}
}
