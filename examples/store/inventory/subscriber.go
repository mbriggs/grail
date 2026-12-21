package inventory

import (
	"context"
	"strings"
	"unicode/utf8"

	"github.com/mbriggs/grail/mailer"
	"github.com/mbriggs/grail/model"
	"github.com/mbriggs/grail/record"
)

func Subscribe(ctx context.Context, db record.DB, productID int64, email string) error {
	normalized := strings.ToLower(strings.TrimSpace(email))
	if !utf8.ValidString(email) || !mailer.ValidAddress(normalized) {
		var errs model.Errors[Subscriber]
		errs.Add(Subscribers.Email, "Enter a valid email address.")
		return errs.Err()
	}
	return db.Transaction(ctx, func(tx record.Tx) error {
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

// Unsubscribe checks the link at deletion time. A token rotation can
// commit while the delete waits for the subscription's row lock.
func Unsubscribe(ctx context.Context, db record.DB, token string) (int64, error) {
	var productID int64
	err := record.ScanRow(ctx, db, "DELETE FROM subscribers WHERE token=$1 RETURNING product_id", []any{token}, &productID)
	return productID, err
}
