# Read products

Return a predictable list of products using the column types generated from your schema.

## Follow the index {#index}

Open the products controller and find the body of Index. The scaffold orders rows by ID so the first product stays first between requests.

```go
return domain.Products.Order(domain.Products.ID.Asc()).All(ctx, c.DB)
```

The relation describes the query. Calling `All` executes it using the supplied context and database. The returned slice belongs to the caller.

## Find low stock {#low-stock}

The packing page needs the most urgent items first. A nightly export needs the same set of products, but it should read a page at a time. Share the filter and choose an order for each task.

Save this as `domain/low.go` in the [SQLite shop](/guides/getting-started). The package name gives us direct access to `Products`. A `sqlite.DB` argument lets the caller supply the pool or a transaction.

```go
package domain

import (
	"context"

	"github.com/mbriggs/grail/record"
	"github.com/mbriggs/grail/record/sqlite"
)

func lowStock() sqlite.Relation[Product] {
	return Products.Where(Products.InventoryCount.Lt(5))
}

func LowStock(ctx context.Context, db sqlite.DB) ([]Product, error) {
	return lowStock().Order(Products.InventoryCount.Asc(), Products.ID.Asc()).All(ctx, db)
}

func WalkLowStock(ctx context.Context, db sqlite.DB, size int, visit func([]Product) error) error {
	return lowStock().FindInBatches(ctx, db, record.BatchOptions[Product]{Size: size}, visit)
}
```

Order by ID last to settle ties on the packing page. A relation is immutable. Calling `low.Order` without keeping its return value leaves the original order unchanged. Run `bin/grail lint` to catch discarded relations.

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

The tray has exactly five units. It should appear in neither result. The mug and bowl tie on stock, so the earlier product comes first. The export takes two queries for three matches at a batch size of two.

## Keep a transaction together {#transaction}

Inside a transaction, pass the transaction handle to every query that must see the same writes. Using the pool in one helper can read an older value on another connection. With one available SQLite connection, it can also wait for the caller to release the connection it already holds.
