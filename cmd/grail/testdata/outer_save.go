// Copied into the generated shop so every dependency must be public.
package web_test

import (
	"context"
	"errors"
	"testing"

	"example.com/shop/domain"
	"example.com/shop/domain/offer"
	"github.com/mbriggs/grail/model"
	"github.com/mbriggs/grail/record"
)

// A rejected save must leave the caller's transaction usable. PostgreSQL
// aborts the whole transaction after a unique violation without a savepoint.
func TestRejectedSaveInTransaction(t *testing.T) {
	ctx := t.Context()
	db := requestDB(t)
	first, err := (offer.Input{SKU: "outer-1", Quantity: 1}).Save(ctx, db, 0, 0)
	if err != nil {
		t.Fatal(err)
	}
	second, err := (offer.Input{SKU: "outer-2", Quantity: 1}).Save(ctx, db, 0, 0)
	if err != nil {
		t.Fatal(err)
	}
	for _, id := range []int64{0, second.ID} {
		err = db.Transaction(ctx, func(tx record.Tx) error {
			_, rejected := (offer.Input{SKU: first.SKU, Quantity: 2}).Save(ctx, tx, id, second.LockVersion)
			issues, ok := errors.AsType[model.Errors[domain.Offer]](rejected)
			if !ok || !issues.Has(domain.Offers.SKU) {
				t.Fatalf("save %d: %v", id, rejected)
			}
			return renameOffer(ctx, tx, first.ID, "still usable")
		})
		if err != nil {
			t.Fatalf("save %d broke the outer transaction: %v", id, err)
		}
		if err = renameOffer(ctx, db, first.ID, "outer-1"); err != nil {
			t.Fatal(err)
		}
	}
}

func renameOffer(ctx context.Context, db record.DB, id int64, sku string) error {
	row, err := domain.Offers.Find(ctx, db, id)
	if err != nil {
		return err
	}
	_, err = (offer.Input{SKU: sku, Quantity: row.Quantity}).Save(ctx, db, id, row.LockVersion)
	return err
}
