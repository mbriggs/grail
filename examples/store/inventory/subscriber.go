package inventory

import (
	"context"
	"net/mail"
	"strings"

	"github.com/jackc/pgx/v5"
	"grail/model"
	"grail/record"
)

func Subscribe(ctx context.Context, db record.DB, productID int64, email string) error {
	email = strings.ToLower(strings.TrimSpace(email))
	address, err := mail.ParseAddress(email)
	if err != nil || address.Address != email {
		var errs model.Errors[Subscriber]
		errs.Add(Subscribers.Email, "Enter a valid email address.")
		return errs.Err()
	}
	return record.TransactionFunc(ctx, db, func(tx pgx.Tx) error {
		// Serialize subscription with the zero-to-positive transition.
		p, err := Products.Where(Products.ID.Eq(productID)).ForShare().First(ctx, tx)
		if err != nil {
			return err
		}
		if p.InStock() {
			return ErrStale
		}
		_, _, err = Subscribers.FindOrCreate(ctx, tx, record.Lookup[Subscriber]{
			Match:       Products.Subscribers.For(p).Where(Subscribers.Email.Eq(email)),
			UniqueIndex: "subscribers_product_id_email_key",
		})
		return err
	})
}
