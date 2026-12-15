package main

import (
	"context"
	"os"
	"testing"

	"example.com/shop/domain"

	"github.com/jackc/pgx/v5"
	"github.com/mbriggs/grail/job"
	"github.com/mbriggs/grail/record"
)

func TestUpgrade(t *testing.T) {
	ctx := t.Context()
	db, err := pgx.Connect(ctx, os.Getenv("DATABASE_URL"))
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close(ctx)
	const q job.Queue[string] = "shop.print"
	if os.Getenv("SHOP_STAGE") == "enqueue" {
		if err := record.TransactionFunc(ctx, db, func(tx pgx.Tx) error { return q.Enqueue(ctx, tx, "Tea") }); err != nil {
			t.Fatal(err)
		}
		return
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
