# Read products

The packing team needs to identify a product from a label and see which items are closest to selling out. Try a lookup that can fail in two ways. Then use one filter for both a packing list and a nightly export.

## Follow the index {#index}

In the [shop](/guides/shop), open the products controller and find the body of `Index`. The scaffold orders rows by ID so the first product stays first between requests. Each result is a [product you can edit](/guides/records#changes).

```go
return domain.Products.Order(domain.Products.ID.Asc()).All(ctx, c.DB)
```

Read the line from left to right. `domain.Products` gives you the generated table and its columns. `Order` returns a collection that describes which rows to read and in what order. Up to this point, Grail has sent nothing to the database. `All` runs the query and returns a slice of products and an error.

## Match a label to one product {#one}

A label says **Jar**. There might be no jar in the catalog, or there might be two sizes with the same name. In either case the packer needs a product ID before choosing a box.

| What you know | What to call |
| --- | --- |
| You have the ID. | `Products.Find(ctx, db, id)` |
| Exactly one row should match the filter. | `jars.Sole(ctx, db)` |
| You want the first matching product in ID order. | `jars.First(ctx, db)` |
| Any matching product will do. | `jars.Take(ctx, db)` |

`First` and `Take` both respect an explicit order. Without one, `First` uses the generated table’s primary key. `Take` leaves the choice to the database.

If two columns identify a row, pass both to `Find`. See how the shop [counts the same product at two warehouses](/guides/composite-keys).

Save this as `domain/lookup_test.go` in either shop. For [PostgreSQL](#postgresql), check the test role before running it.

```go
package domain

import (
	"database/sql"
	"errors"
	"testing"

	"example.com/shop/internal/testapp"
	"github.com/mbriggs/grail/record/core"
)

func TestJarLabel(t *testing.T) {
	ctx := t.Context()
	db := testapp.Database(t)
	jars := Products.Where(Products.Name.Eq("Jar"))
	if _, err := jars.Sole(ctx, db); !errors.Is(err, sql.ErrNoRows) {
		t.Fatalf("empty catalog: %v", err)
	}

	in := Product{Name: "Jar", InventoryCount: 1}
	small, err := Products.Create(ctx, db, Products.Name.Set(in.Name), Products.InventoryCount.Set(in.InventoryCount))
	if err != nil {
		t.Fatal(err)
	}
	match, err := jars.Sole(ctx, db)
	if err != nil || match.ID != small.ID {
		t.Fatalf("one jar: %v, %v", match, err)
	}

	in.InventoryCount = 8
	if _, err := Products.Create(ctx, db, Products.Name.Set(in.Name), Products.InventoryCount.Set(in.InventoryCount)); err != nil {
		t.Fatal(err)
	}
	if _, err := jars.Sole(ctx, db); !errors.Is(err, core.ErrTooManyRows) {
		t.Fatalf("ambiguous label: %v", err)
	}
}
```

```bash
go test -count=1 -v ./domain -run '^TestJarLabel$'
```

The test builds `jars` once. Each call to `Sole` reads the rows that match at that moment. Check the error before reading the product through the returned pointer.

In the last assertion, try `jars.Limit(1).Sole(ctx, db)`. The test fails with `ambiguous label: <nil>`. Grail checks the page you asked for, and that page holds only one jar. Remove the limit to check the whole set. If your shop forbids duplicate names, enforce that rule with a unique index.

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

func lowStock() sqlite.Collection[Product] {
	return Products.Where(Products.InventoryCount.Lt(5))
}

func LowStock(ctx context.Context, db sqlite.DB) ([]Product, error) {
	return lowStock().Order(Products.InventoryCount.Asc(), Products.ID.Asc()).All(ctx, db)
}

func WalkLowStock(ctx context.Context, db sqlite.DB, size int, visit func([]Product) error) error {
	return lowStock().FindInBatches(ctx, db, core.BatchOptions[Product]{Size: size}, visit)
}
```

`Asc()` puts the lowest count first. The mug and bowl tie at three units. Ordering by ID after the count puts the mug first because you created it earlier. Without that second column, the database can return the tied products in either order.

To find the highest count below five, use `Products.InventoryCount.Desc()` and keep the ID order. The mug still wins the tie. The test below uses `First` to read just that product. You’ll find [Desc](https://pkg.go.dev/github.com/mbriggs/grail/arel#NumberField) on `arel.NumberField`, which supplies the ordering methods for the generated number column.

Collections are immutable. Calling `lowStock().Order(Products.ID.Asc())` and discarding the result loses the ordering. Run `bin/grail lint` to catch discarded collections.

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

	"example.com/shop/internal/testapp"
)

func TestLowStock(t *testing.T) {
	ctx := t.Context()
	db := testapp.Database(t)
	for _, in := range []Product{
		{Name: "Mug", InventoryCount: 3},
		{Name: "Tray", InventoryCount: 5},
		{Name: "Cup", InventoryCount: 1},
		{Name: "Bowl", InventoryCount: 3},
	} {
		if _, err := Products.Create(ctx, db, Products.Name.Set(in.Name), Products.InventoryCount.Set(in.InventoryCount)); err != nil {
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

	highest, err := lowStock().
		Order(Products.InventoryCount.Desc(), Products.ID.Asc()).
		First(ctx, db)
	if err != nil {
		t.Fatal(err)
	}
	if highest.Name != "Mug" {
		t.Fatalf("highest count below five: got %s, want Mug", highest.Name)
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

The packing list starts with the cup. Try changing only `Products.ID.Asc()` in the test to `Products.ID.Desc()`. The bowl now wins the tie. Restore `Asc()`.

The first export batch contains the mug and cup, in that order. The second contains just the bowl.

Try changing the batch size from two to three in the call to `WalkLowStock`. The packing assertion still passes. The export now reports a single batch of three, with the names in the same order. Restore the batch size to two.

## Keep a transaction together {#transaction}

Inside a transaction, pass the transaction handle to every query that must see the same writes. Using the pool in one helper can read an older value on another connection. With one available SQLite connection, it can also wait for the caller to release the connection it already holds.

## Try PostgreSQL {#postgresql}

Both test files run unchanged in the [PostgreSQL shop](/guides/records#postgresql). The collection itself uses the database adapter. In `domain/low.go`, replace the `github.com/mbriggs/grail/record/sqlite` import with `github.com/mbriggs/grail/record`. Change `sqlite.Collection` to `record.Collection` and `sqlite.DB` to `record.DB`. Keep `core.BatchOptions`. Run both tests again from the PostgreSQL shop.
