# Read products

The packing team wants to see the products closest to selling out. The nightly export needs the same products in a different order. You’ll write one filter and test both uses. The shop’s index page will keep its original order.

## Follow the index {#index}

In the [shop](/guides/shop), open the products controller and find the body of `Index`. The scaffold orders rows by ID so the first product stays first between requests. Each result is a [product you can edit](/guides/records#changes).

```go
return domain.Products.Order(domain.Products.ID.Asc()).All(ctx, c.DB)
```

Read the line from left to right. `domain.Products` gives you the generated table and its columns. `Order` returns a relation that describes which rows to read and in what order. Up to this point, Grail has sent nothing to the database. `All` runs the query and returns a slice of products and an error.

## Find low stock {#low-stock}

For this shop, low stock means fewer than five units. A product with five units should stay off both lists. Here’s how the same four products should appear.

| Product in creation order | Units | Packing position | Export batch |
| --- | ---: | ---: | ---: |
| Mug | 3 | 2 | 1 |
| Tray | 5 | — | — |
| Cup | 1 | 1 | 1 |
| Bowl | 3 | 3 | 2 |

Save this as `domain/low.go` in the [SQLite shop](/guides/shop). The package name gives us direct access to `Products`. A `sqlite.DB` argument lets the caller supply the pool or a transaction.

```go
package domain

import (
	"context"

	"github.com/mbriggs/grail/record/core"
	"github.com/mbriggs/grail/record/sqlite"
)

func lowStock() sqlite.Relation[Product] {
	return Products.Where(Products.InventoryCount.Lt(5))
}

func LowStock(ctx context.Context, db sqlite.DB) ([]Product, error) {
	return lowStock().Order(Products.InventoryCount.Asc(), Products.ID.Asc()).All(ctx, db)
}

func WalkLowStock(ctx context.Context, db sqlite.DB, size int, visit func([]Product) error) error {
	return lowStock().FindInBatches(ctx, db, core.BatchOptions[Product]{Size: size}, visit)
}
```

The mug and bowl tie at three units. Ordering by ID after the count puts the mug first because you created it earlier. Without that second column, the database can return the tied products in either order.

Relations are immutable. Calling `lowStock().Order(Products.ID.Asc())` and discarding the result loses the ordering. Run `bin/grail lint` to catch discarded relations.

## Walk a large result {#batches}

The export walks by primary key. That cursor stays put when the count changes. Each call to the visitor receives one batch. Returning an error stops the walk. The visitor can send the batch to another system without collecting the entire result in memory.

Rows can enter or leave the filter between queries. Decide whether you need a consistent snapshot before running an export alongside live updates. If so, run the walk in a read transaction and account for how long it will stay open. Keep slow network calls outside the transaction.

## Check order and membership {#test}

Save this as `domain/low_test.go`. The test uses the shop’s embedded migrations to build a temporary database. None of the products in your development shop take part.

```go
package domain

import (
	"slices"
	"testing"

	"example.com/shop/db"
	"github.com/mbriggs/grail/testdb"
	_ "modernc.org/sqlite"
)

func TestLowStock(t *testing.T) {
	ctx := t.Context()
	db := testdb.SQLite(t, database.Migrations)
	for _, in := range []ProductInput{
		{Name: "Mug", InventoryCount: 3},
		{Name: "Tray", InventoryCount: 5},
		{Name: "Cup", InventoryCount: 1},
		{Name: "Bowl", InventoryCount: 3},
	} {
		if _, err := in.Save(ctx, db, 0); err != nil {
			t.Fatal(err)
		}
	}

	rows, err := LowStock(ctx, db)
	if err != nil {
		t.Fatal(err)
	}
	if len(rows) != 3 || rows[0].Name != "Cup" || rows[1].Name != "Mug" || rows[2].Name != "Bowl" {
		t.Fatalf("packing order %v", rows)
	}

	var batches []int
	var names []string
	err = WalkLowStock(ctx, db, 2, func(page []Product) error {
		batches = append(batches, len(page))
		for _, row := range page {
			names = append(names, row.Name)
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	if !slices.Equal(batches, []int{2, 1}) || !slices.Equal(names, []string{"Mug", "Cup", "Bowl"}) {
		t.Fatalf("export %v in batches %v", names, batches)
	}
}
```

```bash
go test -count=1 -v ./domain -run '^TestLowStock$'
```

The packing list starts with the cup. The first export batch contains the mug and cup, in that order. The second contains just the bowl.

Try changing the batch size from two to three in the call to `WalkLowStock`. The packing assertion still passes. The export now reports a single batch of three, with the names in the same order. Restore the batch size to two.

## Keep a transaction together {#transaction}

Inside a transaction, pass the transaction handle to every query that must see the same writes. Using the pool in one helper can read an older value on another connection. With one available SQLite connection, it can also wait for the caller to release the connection it already holds.
