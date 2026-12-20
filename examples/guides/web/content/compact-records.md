# Work with compact records

A depot manager needs a list of empty shelves and a total for the whole
depot. Build both in a small app where you can change the stock rules
without recompiling the generated records.

## Choose a layout {#layout}

Start with the [ordinary shop](/guides/shop) if you want to load a
product and [its reviews](/guides/reviews) together. That scaffold
generates associations and preloads.

Use `--compact` when you mostly filter and save records and write SQL
for reports. It generates a smaller set of methods and gives each
resource its own input and controller packages. Both layouts keep the
database’s foreign keys.

In a new terminal, start in the [Grail checkout](/guides/shop#requirements).
Use a fresh directory next to it. Leave the shop as it is.

```bash
go run ./cmd/grail new --sqlite --compact --module example.com/depot --source "$PWD" ../depot
cd ../depot
bin/grail generate scaffold Product name:string inventory_count:integer
bin/grail db:prepare
go test -count=1 -v ./web -run '^TestProducts$'
```

Open `grail.json`. The `domain` package has `"compact": true`. Follow a
product from the form to the database.

| File | What to look for |
| --- | --- |
| `web/routes.go` | The product routes use `products.Actions`. |
| `web/controllers/products/products_controller.go` | `RecordForm` pairs `product.Input` with `domain.Product`. |
| `domain/product/input.go` | `Input` validates the count and calls `domain.Products.Create` for a new product. |
| `domain/records.gen.go` | Grail generates `Product`, its columns and a typed collection for reading products. |

The `product` package imports `domain`. When you change only the input,
Go can reuse the compiled records. Editing the schema or a query still
changes the generated package.

## Count the stock {#totals}

An empty shelf still counts as a product. If the depot carries mugs
and trays and has five mugs left, the totals are two products and five
units. Before the first delivery both totals should be zero.

Put this query in `domain/queries.sql` beside `records.gen.go`.

```sql
-- name: StockTotals :one
-- result: products int64, units int64
SELECT count(*) AS products, coalesce(sum(inventory_count), 0) AS units
FROM products;
```

`count(*)` returns zero for an empty table. `sum` returns NULL, so
`coalesce` supplies the zero the manager expects. The query always
returns one row. Generate the [checked SQL](/guides/review-report#generate)
function and find `StockTotalsRow` in `domain/records.gen.go`.

```bash
bin/grail db:generate
```

## Find the empty shelf {#test}

Save this as `domain/stock_test.go`. Use `package domain_test` so the
test can import both packages. Importing `product` from inside `domain`
would create an import cycle.

```go
package domain_test

import (
	"testing"

	"example.com/depot/internal/testapp"
	"example.com/depot/domain"
	"example.com/depot/domain/product"
)

func TestStocktake(t *testing.T) {
	ctx := t.Context()
	db := testapp.Database(t)
	check := func(products, units int64) {
		t.Helper()
		got, err := domain.StockTotals(ctx, db)
		if err != nil {
			t.Fatal(err)
		}
		if got.Products != products || got.Units != units {
			t.Fatalf("got %+v, want %d products and %d units", got, products, units)
		}
	}
	check(0, 0)
	for _, in := range []product.Input{
		{Name: "Mug", InventoryCount: 5},
		{Name: "Tray", InventoryCount: 0},
	} {
		if _, err := in.Save(ctx, db, 0); err != nil {
			t.Fatal(err)
		}
	}
	check(2, 5)

	p := domain.Products
	empty, err := p.Where(p.InventoryCount.Eq(0)).All(ctx, db)
	if err != nil {
		t.Fatal(err)
	}
	if len(empty) != 1 || empty[0].Name != "Tray" {
		t.Fatalf("empty shelves: %v", empty)
	}
}
```

```bash
go test -count=1 -v ./domain -run '^TestStocktake$'
```

The list needs products, so the test filters the collection. The
manager’s report needs two numbers, so the database computes them
without loading every product into Go.

## Change the stock rule {#rule}

The depot manager wants to reject negative counts. Add the following
lines at the end of `TestStocktake`, inside the function, and rerun it.

```go
bad := product.Input{Name: "Cup", InventoryCount: -1}
if !bad.Validate().HasCode(p.InventoryCount, "negative_stock") {
	t.Fatal("accepted a negative count")
}
```

Expect `accepted a negative count`. In `domain/product/input.go`,
insert this check before `return errs` in `Input.Validate`.

```go
if in.InventoryCount < 0 {
	errs.AddCode(domain.Products.InventoryCount, "negative_stock", "Enter zero or more.")
}
```

Run the test again. It passes with the same query and generated records.
The tray still belongs on the list because zero is a valid count.

## Run the same report on PostgreSQL {#postgresql}

You can try the same count on PostgreSQL without changing the SQLite
app. Use a local role that can create databases and choose an unused
test database name. Open a new terminal in the Grail checkout.

```bash
go run ./cmd/grail new --compact --module example.com/depot --source "$PWD" ../pgdepot
cd ../pgdepot
bin/grail generate scaffold Product name:string inventory_count:integer
cp ../depot/domain/queries.sql domain/
export GRAIL_APP_TEST_URL=postgres:///depot_test
DATABASE_URL="$GRAIL_APP_TEST_URL" bin/grail db:prepare
cp ../depot/domain/stock_test.go domain/
```

The projects share a module name. Repeat the validation edit in
`domain/product/input.go`. Run the same stocktake test in either project.
The generated `testapp.Database(t)` opens a private database for each run.

This test needs only one connection. You can also run it in a
[rollback transaction](/guides/testing#isolation) on PostgreSQL. In
`domain/stock_test.go`, replace the `example.com/depot/internal/testapp`
import with `"os"` and `"github.com/mbriggs/grail/testdb"`. Replace
the line that calls `testapp.Database` with this one.

```go
db := testdb.PostgresTx(t, os.Getenv("GRAIL_APP_TEST_URL"))
```

```bash
go test -count=1 -v ./domain -run '^TestStocktake$'
go test -count=1 -v ./web -run '^TestProducts$'
```

Both tests use the [test database](/guides/testing#isolation). Each
transaction rolls back, so a second stocktake starts with zero units.
