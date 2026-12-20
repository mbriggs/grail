# Share a stock list across packages

The shop sells its last tin of tea. On the next read, tea should disappear from the packing list. You’ll give the packing team a list that stays current without copying stock counts or synchronizing two tables.

## Decide whether to split {#boundary}

Start with the package that owns the data. If the packing team needs one product’s name, call a function in the product package. If it needs a whole list, avoid making that call once per row.

| What the shop needs | Where the code belongs |
| --- | --- |
| Show products with their reviews | Keep both tables in the same package and [preload the reviews](/guides/reviews). |
| List the products a packer can ship | Give the packing package a view of the IDs and names of products in stock. |
| Reserve the last tin for an order | Ask the product package to check and update stock in the [same transaction](/guides/transactions) as the order. |

Grail generates associations within a package. A foreign key still works across packages. For instance, an order line can hold a product ID and the database can reject an unknown ID. The foreign key alone can’t tell a packer whether the product is in stock.

## Publish two columns {#view}

From the [shop](/guides/shop), generate an empty migration. Stop the server before changing the schema. Use a development database with no other pending changes.

```bash
bin/grail generate migration PublishAvailableItems
```

Replace the contents of the new file ending in `_publish_available_items.sql` under `db/migrate` with the following SQL. Both engines accept it.

```sql
CREATE VIEW available_items AS
SELECT id, name
FROM products
WHERE inventory_count > 0;

---- create above / drop below ----

DROP VIEW available_items;
```

The view reads current rows on each query. Updating a count requires no second write. Keep the column list explicit so a future column on products stays private to that table.

## Assign the view {#package}

Create `grail.json` at the root of the generated shop. This is the complete configuration for this example. If you already have a configuration, add the packing entry to your existing list.

```json
{
  "records": [
    {"package": "domain", "output": "domain/records.gen.go"},
    {
      "package": "packing",
      "output": "packing/records.gen.go",
      "tables": ["available_items"]
    }
  ]
}
```

One package may omit `tables`. It receives the remaining application tables. The explicit entry gives packing just the view. Run these commands in order. `db:migrate` applies the migration and generates `packing/records.gen.go`. Then `db:inspect` shows the database catalog and `db:generate --check` checks the generated files without rewriting them.

```bash
bin/grail db:migrate
bin/grail db:inspect
bin/grail db:generate --check
```

Find `available_items` in the catalog. Check its kind and the columns `id` and `name`. Open `packing/records.gen.go`. You can query `AvailableItems` but Grail generates no store for saving an `AvailableItem`. The database reports view columns as nullable, so handle pointers even when the underlying table requires a name.

## Test the boundary {#test}

In the SQLite shop, save this as `packing/stock_test.go`. The external test package deliberately knows about both sides. It uses the normal product operation to change stock, then asks packing what is available.

```go
package packing_test

import (
	"testing"

	database "example.com/shop/db"
	"example.com/shop/domain"
	"example.com/shop/packing"
	"github.com/mbriggs/grail/testdb"
	_ "modernc.org/sqlite"
)

func TestPackingList(t *testing.T) {
	ctx := t.Context()
	db := testdb.SQLite(t, database.Migrations)
	input := domain.ProductInput{Name: "Tea", InventoryCount: 1}
	tea, err := input.Save(ctx, db, 0)
	if err != nil {
		t.Fatal(err)
	}
	items := packing.AvailableItems.Order(packing.AvailableItems.ID.Asc())
	rows, err := items.All(ctx, db)
	if err != nil || len(rows) != 1 || rows[0].Name == nil || *rows[0].Name != "Tea" {
		t.Fatalf("expected tea, got %v, %v", rows, err)
	}
	input.InventoryCount = 0
	if _, err := input.Save(ctx, db, tea.ID); err != nil {
		t.Fatal(err)
	}
	rows, err = items.All(ctx, db)
	if err != nil || len(rows) != 0 {
		t.Fatalf("expected an empty list, got %v, %v", rows, err)
	}
}
```

```bash
go test -count=1 -v ./packing -run '^TestPackingList$'
```

The first call to `All` returns tea. Saving a count of zero changes only the product row. The second call runs the same query again and gets an empty list. The packing code never has to read a count or decide what zero means.

Try changing `input.InventoryCount = 0` to `input.InventoryCount = 1` and run the test again. The last assertion should fail because one tin is still available. Restore the zero before continuing.

## Try PostgreSQL {#postgresql}

In the separate [PostgreSQL shop](/guides/migrations#postgresql), repeat the migration and configuration steps. Copy the test, change the three `example.com/shop` imports to `example.com/pgshop` and replace the SQLite driver import with `"os"`. Use this line to open a fresh database for the test.

```go
db := testdb.Postgres(t, os.Getenv("GRAIL_APP_TEST_URL"), database.Migrations)
```

Use a direct `GRAIL_APP_TEST_URL` on a dedicated test server where the test role can create databases. The helper connects there to create a private database and drops that copy after the test. Keep the scaffold's separate request test database in sync too.

```bash
DATABASE_URL="${GRAIL_APP_TEST_URL:?Set the test database URL}" bin/grail db:prepare
go test -count=1 -v ./packing -run '^TestPackingList$'
```

## Change the packing list {#change}

Suppose packers need a shelf number next. Add the shelf number to the product table, include it in the view and regenerate the records. Check the new field in the packing test. If the shop changes how it stores shelf numbers later, you can keep the packing code intact by preserving the column name and type in the view.

The view controls which fields Grail generates for `packing.AvailableItems`. It leaves the application connection’s database permissions unchanged. A packer can also read the list just before someone else buys the last tin. Check stock again when you reserve it.
