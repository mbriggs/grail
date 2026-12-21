package main

import (
	"errors"
	"slices"
	"testing"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/mbriggs/grail/examples/store/inventory"
	"github.com/mbriggs/grail/mailer/deliveries"
	"github.com/mbriggs/grail/record/pg"
)

// Rails autosave_association_test exercises destruction followed by a failed
// child save and reuse of a unique value. Here the order is explicit and
// the restock batch must follow the same transaction as the subscribers.
func TestNestedRestock(t *testing.T) {
	for _, outcome := range []string{"child conflict", "outer rollback", "commit"} {
		t.Run(outcome, func(t *testing.T) {
			t.Parallel()
			ctx, db := t.Context(), storeDB(t)
			p, s := inventory.Products, inventory.Subscribers
			product, err := (inventory.ProductInput{Name: "Tea"}).Save(ctx, pg.Wrap(db), 0)
			check(t, err)
			children := p.Subscribers.For(&product)
			first, err := children.Create(ctx, pg.Wrap(db), s.Email.Set("first@example.org"))
			check(t, err)
			omitted, err := children.Create(ctx, pg.Wrap(db), s.Email.Set("keep@example.org"))
			check(t, err)
			var replacement inventory.Subscriber
			var committed, rolled int
			abort := errors.New("cancel outer transaction")
			err = pg.TransactionFunc(ctx, db, func(outer pgx.Tx) error {
				transactionFuncErr := pg.TransactionFunc(ctx, outer, func(tx pgx.Tx) error {
					check(t, pg.AfterCommit(tx, func() { committed++ }))
					check(t, pg.AfterRollback(tx, func() { rolled++ }))
					n, deleteAllErr := children.Where(s.ID.Eq(first.ID)).DeleteAll(ctx, pg.Wrap(tx))
					if deleteAllErr != nil || n != 1 {
						t.Fatal(n, deleteAllErr)
					}
					var createErr error
					replacement, createErr = children.Create(ctx, pg.Wrap(tx), s.Email.Set(first.Email))
					check(t, createErr)
					_, saveErr := (inventory.ProductInput{Name: "Tea", InventoryCount: 5}).SaveIfCurrent(ctx, pg.Wrap(tx), product.ID, product.LockVersion)
					check(t, saveErr)
					if outcome == "child conflict" {
						replacement.Email = omitted.Email
						_, updateErr := children.Save(ctx, pg.Wrap(tx), replacement)
						return updateErr
					}
					return nil
				})
				if outcome == "child conflict" {
					var conflict *pgconn.PgError
					if !errors.As(transactionFuncErr, &conflict) || conflict.Code != "23505" || conflict.ConstraintName != "subscribers_product_id_email_key" || rolled != 1 {
						t.Fatal(transactionFuncErr, rolled)
					}
					// A recovered savepoint must leave the outer transaction usable.
					_, findErr := p.Find(ctx, pg.Wrap(outer), product.ID)
					return findErr
				}
				check(t, transactionFuncErr)
				if committed != 0 || rolled != 0 {
					t.Fatal("early callback", committed, rolled)
				}
				if outcome == "outer rollback" {
					return abort
				}
				return nil
			})
			if outcome == "outer rollback" {
				if !errors.Is(err, abort) {
					t.Fatal(err)
				}
			} else {
				check(t, err)
			}
			want := 0
			expected := first
			if outcome == "commit" {
				want = 1
				expected = replacement
			}
			if committed != want || rolled != 1-want {
				t.Fatal(committed, rolled)
			}
			saved, err := p.Find(ctx, pg.Wrap(db), product.ID)
			check(t, err)
			if saved.InventoryCount != int32(5*want) || saved.LockVersion != int64(want) {
				t.Fatal(saved)
			}
			rows, err := children.Order(s.Email.Asc()).All(ctx, pg.Wrap(db))
			check(t, err)
			if len(rows) != 2 || s.Diff(&expected, &rows[0]).Any() || s.Diff(&omitted, &rows[1]).Any() {
				t.Fatal(rows)
			}
			for i := 0; i <= 2*want; i++ {
				worked, deliverRestockErr := inventory.DeliverRestock(ctx, db)
				if deliverRestockErr != nil || worked != (i < 2*want) {
					t.Fatal(i, worked, deliverRestockErr)
				}
			}
			letters, err := deliveries.All(ctx, db)
			check(t, err)
			var recipients []string
			for _, letter := range letters {
				recipients = append(recipients, letter.To[0].Address)
			}
			slices.Sort(recipients)
			if len(recipients) != 2*want || (want == 1 && !slices.Equal(recipients, []string{first.Email, omitted.Email})) {
				t.Fatal(letters)
			}
		})
	}
}
