package inventory

import (
	"errors"
	"net/mail"
	"os"
	"strings"
	"testing"

	"github.com/mbriggs/grail/internal/testdb"
	"github.com/mbriggs/grail/mailer"
	"github.com/mbriggs/grail/model"
	"github.com/mbriggs/grail/record"
	"github.com/mbriggs/grail/record/pg"
)

func TestSubscriptionRecipient(t *testing.T) {
	ctx, db := t.Context(), testdb.Postgres(t, os.DirFS("../db/migrate"))
	records := pg.Open(db)
	item, err := Products.Create(ctx, records, Products.Name.Set("Tea"))
	if err != nil {
		t.Fatal(err)
	}
	// U+023A expands from two to three UTF-8 bytes when lowercased.
	for _, raw := range []string{"bad\xff@example.org", strings.Repeat("Ⱥ", 323) + "@example.org"} {
		subscribeErr := Subscribe(ctx, records, item.ID, raw)
		if issues, ok := errors.AsType[model.Errors[Subscriber]](subscribeErr); !ok || issues.First("email") == "" {
			t.Errorf("expected email rejection, got %v", subscribeErr)
		}
	}
	const domain = "@example.org"
	address := strings.Repeat("a", 980-len(domain)) + domain
	if subscribeErr := Subscribe(ctx, records, item.ID, " "+strings.ToUpper(address)+" "); subscribeErr != nil {
		t.Fatal(subscribeErr)
	}
	sub, err := Subscribers.Sole(ctx, records)
	if err != nil || sub.Email != address {
		t.Fatal("expected a single normalized recipient", err)
	}
	letter := mailer.Message{From: mail.Address{Address: "alerts@example.org"}, ID: "restock@example.org"}
	letter.To = []mail.Address{{Address: sub.Email}}
	if _, err := letter.Encode(sub.CreatedAt); err != nil {
		t.Fatal(err)
	}
}

// The first insert can fail at commit even though the final insert and both
// savepoints succeed. Neither submission owns the transaction error.
func TestDeferredSubscription(t *testing.T) {
	ctx, db := t.Context(), testdb.Postgres(t, os.DirFS("../db/migrate"))
	records := pg.Open(db)
	item, err := Products.Create(ctx, records, Products.Name.Set("Tea"))
	if err != nil {
		t.Fatal(err)
	}
	_, err = db.Exec(ctx, `
 ALTER TABLE subscribers ALTER CONSTRAINT subscribers_product_id_fkey DEFERRABLE INITIALLY DEFERRED;
 ALTER TABLE subscribers ADD CONSTRAINT one_email UNIQUE(email) DEFERRABLE INITIALLY DEFERRED;`)
	if err != nil {
		t.Fatal(err)
	}
	other, err := Products.Create(ctx, records, Products.Name.Set("Coffee"))
	if err != nil {
		t.Fatal(err)
	}
	s := Subscribers
	const email = "existing@example.org"
	if _, err := Subscribers.Create(ctx, records, s.ProductID.Set(other.ID), s.Email.Set(email)); err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct {
		email, code, name string
		product           int64
	}{
		{product: 0, email: "missing@example.org", code: pg.ForeignKeyViolation, name: "subscribers_product_id_fkey"},
		{product: item.ID, email: email, code: pg.UniqueViolation, name: "one_email"},
	} {
		var committed, rolledBack [2]int
		var inserted int
		row, err := record.Transaction(ctx, records, func(tx record.Tx) (Subscriber, error) {
			var last Subscriber
			for i, input := range []Subscriber{{ProductID: tc.product, Email: tc.email}, {ProductID: item.ID, Email: "valid@example.org"}} {
				saved, err := record.Transaction(ctx, tx, func(sp record.Tx) (Subscriber, error) {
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
		if !pg.Constraint(err, tc.code, tc.name) || row.ID != 0 || inserted != 2 || committed != [2]int{} || rolledBack != [2]int{1, 1} {
			t.Fatal(tc.name, row.ID, inserted, committed, rolledBack, err)
		}
		if survivor, err := s.Sole(ctx, records); err != nil || survivor.ProductID != other.ID || survivor.Email != email {
			t.Fatal(survivor.ID, err)
		}
	}
}
