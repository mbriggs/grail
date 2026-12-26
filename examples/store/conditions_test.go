package main

import (
	"fmt"
	"maps"
	"slices"
	"testing"

	"github.com/mbriggs/grail/arel"
	inv "github.com/mbriggs/grail/examples/store/inventory"
	"github.com/mbriggs/grail/record"
)

func TestStockConditions(t *testing.T) {
	t.Parallel()
	ctx, db := t.Context(), storeDB(t)
	p, s := inv.Products, inv.Subscribers
	for i, count := range []int32{0, 1, 4, 5} {
		product, err := p.Create(ctx, db, p.Name.Set(fmt.Sprintf("Tea %d", i)), p.InventoryCount.Set(count))
		check(t, err)
		if i%2 == 0 {
			// Two subscribers to one product still count it once.
			for _, email := range []string{"a@example.org", "b@example.org"} {
				_, err = s.Create(ctx, db, s.ProductID.Set(product.ID), s.Email.Set(email))
				check(t, err)
			}
		}
	}
	_, err := p.Create(ctx, db, p.Name.Set("Mug"), p.InventoryCount.Set(0))
	check(t, err)
	conditions := map[string]arel.Predicate[*inv.Product]{
		"all":  arel.True[*inv.Product](),
		"low":  p.InventoryCount.Between(1, 4),
		"gone": p.InventoryCount.Eq(0),
		"watched": arel.Exists[*inv.Product](s.Where(
			arel.ColumnOf(s.ProductID).Expr().EqExpr(arel.Ref[*inv.Subscriber]("products", p.ID)))),
	}
	tea := p.Where(p.Name.ContainsFold("TEA")).Order(p.Name.Asc())
	counts, err := record.Counts(ctx, db, tea, conditions)
	check(t, err)
	if want := map[string]int64{"all": 4, "low": 2, "gone": 1, "watched": 2}; !maps.Equal(counts, want) {
		t.Fatal(counts, want)
	}
	// Which products are both low and watched? The counts alone can't say.
	matches, err := record.Matches(ctx, db, tea, p.ID, conditions)
	check(t, err)
	urgent, err := matches.All("low", "watched")
	check(t, err)
	third, err := p.Where(p.Name.Eq("Tea 2")).Sole(ctx, db)
	check(t, err)
	if !slices.Equal(urgent, []int64{third.ID}) {
		t.Fatal(urgent, third.ID)
	}
}
