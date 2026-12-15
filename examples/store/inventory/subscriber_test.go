package inventory

import (
	"errors"
	"os"
	"testing"

	"github.com/jackc/pgx/v5"
	"grail/internal/testdb"
	"grail/model"
	"grail/record"
)

// The first insert can fail at commit even though the final insert and both
// savepoints succeed. Neither submission owns the transaction error.
func TestDeferredSubscription(t *testing.T) {
	ctx, db := t.Context(), testdb.Postgres(t, os.DirFS("../db/migrate"))
	item, err := Products.Create(ctx, db, Products.Name.Set("Tea"))
	if err != nil {
		t.Fatal(err)
	}
	_, err = db.Exec(ctx, `
 ALTER TABLE subscribers ALTER CONSTRAINT subscribers_product_id_fkey DEFERRABLE INITIALLY DEFERRED;
 ALTER TABLE subscribers ADD CONSTRAINT one_email UNIQUE(email) DEFERRABLE INITIALLY DEFERRED;`)
	if err != nil {
		t.Fatal(err)
	}
	other, err := Products.Create(ctx, db, Products.Name.Set("Coffee"))
	if err != nil {
		t.Fatal(err)
	}
	s := Subscribers
	const email = "existing@example.org"
	if _, err := Subscribers.Create(ctx, db, s.ProductID.Set(other.ID), s.Email.Set(email)); err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct {
		product           int64
		email, code, name string
	}{
		{0, "missing@example.org", record.ForeignKeyViolation, "subscribers_product_id_fkey"},
		{item.ID, email, record.UniqueViolation, "one_email"},
	} {
		var committed, rolledBack [2]int
		var inserted int
		row, err := record.Transaction(ctx, db, func(tx pgx.Tx) (Subscriber, error) {
			var last Subscriber
			for i, input := range []Subscriber{{ProductID: tc.product, Email: tc.email}, {ProductID: item.ID, Email: "valid@example.org"}} {
				saved, err := record.Transaction(ctx, tx, func(sp pgx.Tx) (Subscriber, error) {
					if err := record.AfterCommit(sp, func() { committed[i]++ }); err != nil {
						return Subscriber{}, err
					}
					if err := record.AfterRollback(sp, func() { rolledBack[i]++ }); err != nil {
						return Subscriber{}, err
					}
					return Subscribers.Create(ctx, sp, s.ProductID.Set(input.ProductID), s.Email.Set(input.Email))
				})
				if err != nil {
					return Subscriber{}, err
				}
				if saved.ID != 0 {
					inserted++
				}
				last = saved
			}
			return last, nil
		})
		if _, ok := errors.AsType[model.Errors[Subscriber]](err); ok {
			t.Fatal("commit failure blamed on subscriber input", err)
		}
		if !record.Constraint(err, tc.code, tc.name) || row.ID != 0 || inserted != 2 || committed != [2]int{} || rolledBack != [2]int{1, 1} {
			t.Fatal(tc.name, row.ID, inserted, committed, rolledBack, err)
		}
		if survivor, err := s.Sole(ctx, db); err != nil || survivor.ProductID != other.ID || survivor.Email != email {
			t.Fatal(survivor.ID, err)
		}
	}
}
