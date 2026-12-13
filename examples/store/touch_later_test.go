package main

import (
	"errors"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"
	inv "grail/examples/store/inventory"
	"grail/record"
)

func TestDeferredProductTouch(t *testing.T) {
	ctx, db := t.Context(), storeDB(t)
	p := inv.Products
	product, err := inv.CreateProduct(ctx, db, p.Name.Set("Tea"))
	check(t, err)
	if err := inv.TouchProductLater(ctx, db, product.ID, 0); !errors.Is(err, record.ErrUnmanagedTransaction) {
		t.Fatal(err)
	}
	initial := time.Unix(111, 0).UTC()
	end := time.Unix(222, 0).UTC()
	abort := errors.New("abort")
	var closed pgx.Tx
	check(t, record.TransactionFunc(ctx, db, func(tx pgx.Tx) error {
		closed = tx
		check(t, inv.TouchProductLater(ctx, tx, product.ID, 0, record.TouchOptions[inv.Product]{Time: &initial, Columns: record.Timestamps[inv.Product]{p.CreatedAt}}))
		err := pgx.BeginFunc(ctx, tx, func(sp pgx.Tx) error {
			got, err := inv.TouchProduct(ctx, sp, product.ID, 0, record.TouchOptions[inv.Product]{Time: &end})
			check(t, err)
			if got.LockVersion != 1 || !got.CreatedAt.Equal(end) {
				t.Fatal(got)
			}
			return abort
		})
		if !errors.Is(err, abort) {
			t.Fatal(err)
		}
		check(t, record.TransactionFunc(ctx, tx, func(sp pgx.Tx) error {
			return inv.TouchProductLater(ctx, sp, product.ID, 0, record.TouchOptions[inv.Product]{Time: &end})
		}))
		got, err := inv.FindProduct(ctx, tx, product.ID)
		check(t, err)
		if got.LockVersion != 0 || !got.CreatedAt.Equal(product.CreatedAt) {
			t.Fatal(got)
		}
		if err := inv.TouchProductLater(ctx, tx, product.ID, 1); !errors.Is(err, record.ErrStale) {
			t.Fatal(err)
		}
		return nil
	}))
	if err := inv.TouchProductLater(ctx, closed, product.ID, 1); !errors.Is(err, pgx.ErrTxClosed) {
		t.Fatal(err)
	}
	got, err := inv.FindProduct(ctx, db, product.ID)
	check(t, err)
	if got.LockVersion != 1 || !got.CreatedAt.Equal(end) || !got.UpdatedAt.Equal(end) {
		t.Fatal(got)
	}
	check(t, record.TransactionFunc(ctx, db, func(tx pgx.Tx) error {
		check(t, inv.TouchProductLater(ctx, tx, got.ID, 1))
		return pgx.BeginFunc(ctx, tx, func(sp pgx.Tx) error {
			_, err := inv.DestroyProduct(ctx, sp, got.ID, 1)
			return err
		})
	}))
	if _, err := inv.FindProduct(ctx, db, got.ID); !errors.Is(err, pgx.ErrNoRows) {
		t.Fatal(err)
	}
}

func TestDeferredTouchRollsBackSubscription(t *testing.T) {
	ctx, db := t.Context(), storeDB(t)
	p := inv.Products
	a, err := inv.CreateProduct(ctx, db, p.Name.Set("Tea"))
	check(t, err)
	b, err := inv.CreateProduct(ctx, db, p.Name.Set("Coffee"))
	check(t, err)
	var rolled, committed int
	result, err := record.Transaction(ctx, db, func(tx pgx.Tx) (int, error) {
		check(t, record.AfterRollback(tx, func() { rolled++ }))
		check(t, record.AfterCommit(tx, func() { committed++ }))
		check(t, inv.Subscribe(ctx, tx, a.ID, "tea@example.org"))
		check(t, inv.TouchProductLater(ctx, tx, a.ID, 0))
		check(t, inv.TouchProductLater(ctx, tx, b.ID, 9))
		return 42, nil
	})
	if !errors.Is(err, record.ErrStale) || result != 0 || rolled != 1 || committed != 0 {
		t.Fatal(result, err, rolled, committed)
	}
	after, err := inv.FindProduct(ctx, db, a.ID)
	check(t, err)
	n, err := inv.Subscribers.Count(ctx, db)
	check(t, err)
	if n != 0 || after.LockVersion != 0 || !after.UpdatedAt.Equal(a.UpdatedAt) {
		t.Fatal(n, after)
	}
}
