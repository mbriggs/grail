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
	"github.com/mbriggs/grail/record/pg"
)

func TestUpgrade(t *testing.T) {
	ctx := t.Context()
	conn, err := pgx.Connect(ctx, os.Getenv("DATABASE_URL"))
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close(ctx)
	db := pg.Wrap(conn)
	const receipts job.Queue[string] = "shop.receipts"
	const q job.Queue[string] = "shop.print"
	if os.Getenv("SHOP_STAGE") == "enqueue" {
		if err := db.Transaction(ctx, func(tx record.Tx) error {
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
		poll, pollErr := receipts.HandleTx(func(ctx context.Context, tx record.Tx, id int64, name string) error {
			return deliveries.Capture(ctx, tx, id, receipt(name))
		}).Poll(db)
		if pollErr != nil {
			t.Fatal(pollErr)
		}
		ok, err := poll(ctx)
		if !ok || err != nil {
			t.Fatal(ok, err)
		}
		return
	}
	captured, err := deliveries.All(ctx, db)
	checkReceipt(t, captured, err)
	var saved int
	if err := conn.QueryRow(ctx, "SELECT inventory_count FROM products WHERE name='Coffee'").Scan(&saved); err != nil || saved != 4 {
		t.Fatal(saved, err)
	}
	deliver := func(ctx context.Context, tx record.Tx, _ int64, name string) error {
		_, err := domain.Products.Create(ctx, tx, domain.Products.Name.Set(name), domain.Products.InventoryCount.Set(1))
		return err
	}
	for _, want := range []bool{true, false} {
		poll2, pollErr := q.HandleTx(deliver).Poll(db)
		if pollErr != nil {
			t.Fatal(pollErr)
		}
		if worked, err := poll2(ctx); err != nil || worked != want {
			t.Fatal(worked, err)
		}
	}
	var n int
	if err := conn.QueryRow(ctx, "SELECT count(*) FROM products WHERE name='Tea'").Scan(&n); err != nil || n != 1 {
		t.Fatal(n, err)
	}
}
