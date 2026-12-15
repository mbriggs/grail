package inventory

import (
	"context"
	"strings"
	"unicode/utf8"

	"github.com/jackc/pgx/v5"
	"grail/internal/outbound"
	"grail/model"
	"grail/record"
)

func Subscribe(ctx context.Context, db record.DB, productID int64, email string) error {
	normalized := strings.ToLower(strings.TrimSpace(email))
	if !utf8.ValidString(email) || !outbound.ValidAddress(normalized) {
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
			Match:       Products.Subscribers.For(p).Where(Subscribers.Email.Eq(normalized)),
			UniqueIndex: "subscribers_product_id_email_key",
		})
		return err
	})
}
