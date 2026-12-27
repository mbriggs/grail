package main

import (
	"context"
	"errors"
	"strings"
	"testing"

	"example.com/shop/domain"
	"example.com/shop/internal/testapp"
	"github.com/mbriggs/grail/mailer"
	"github.com/mbriggs/grail/record"
)

func TestSharedWorker(t *testing.T) {
	ctx := t.Context()
	db := testapp.Records(t)
	check := func(err error) {
		t.Helper()
		if err != nil {
			t.Fatal(err)
		}
	}
	category, err := domain.Categories.Create(ctx, db, domain.Categories.Name.Set("Kitchen"))
	check(err)
	item, err := domain.Items.Create(ctx, db, domain.Items.Name.Set("Cup"), domain.Items.CategoryID.Set(category.ID), domain.Items.Quantity.Set(5))
	check(err)
	passwords, err := domain.NewPasswords(strings.Repeat("ab", 32))
	check(err)
	const email = "buyer@example.org"
	_, err = domain.CreateUser(ctx, db, email, "a long enough password")
	check(err)
	sent := 0
	runtime, err := queues(db, &mailer.Delivery{})
	check(err)
	runtime, err = withPasswordMail(runtime, db, domain.PasswordMailer{Passwords: passwords, Origin: "https://shop.example", From: "staff@shop.example", Deliver: func(context.Context, mailer.Message) error { sent++; return nil }})
	check(err)
	cancelled := errors.New("cancel")
	err = db.Transaction(ctx, func(tx record.Tx) error {
		if err := domain.SellOne(ctx, tx, item.ID); err != nil {
			return err
		}
		return cancelled
	})
	if !errors.Is(err, cancelled) {
		t.Fatal(err)
	}
	verify := func(quantity, alerts int64) {
		t.Helper()
		check(runtime.Drain(ctx, db))
		row, err := domain.Items.Find(ctx, db, item.ID)
		check(err)
		n, err := domain.Alerts.Where(domain.Alerts.ItemID.Eq(item.ID)).Count(ctx, db)
		check(err)
		if int64(row.Quantity) != quantity || n != alerts {
			t.Fatal(row.Quantity, n)
		}
	}
	verify(5, 0)
	check(domain.RequestReset(ctx, db, email))
	check(domain.SellOne(ctx, db, item.ID))
	check(domain.SellOne(ctx, db, item.ID))
	verify(3, 1)
	if sent != 1 {
		t.Fatalf("delivered %d reset messages", sent)
	}
}
