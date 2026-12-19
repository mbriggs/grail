# Share a stock list across packages

Give the packing team a list of products it can ship. Keep product edits in the shop's existing domain package.

## Decide whether to split {#boundary}

For a single lookup, start by calling the package that owns the data. A packing list has a different job. It needs many names, must exclude empty shelves and has no use for prices or product write rules. A SQL view gives the packing package a small, typed query of its own.

A foreign key can still enforce a relationship between tables owned by different packages. Grail generates associations within a package. A view earns its place when another package needs a stable read of that data.

## Publish two columns {#view}

From the [shop](/guides/getting-started), generate an empty migration. Stop the server before changing the schema. Use a development database with no other pending changes.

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

One package may omit `tables`. It receives the remaining application tables. The explicit entry gives packing just the view. Apply the migration, inspect the database and check the generated files.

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

	"example.com/shop/db"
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

The same relation sees the updated count on its second read. Production code in packing needs no import of the product domain. The package boundary helps organize code. It does not limit the database permissions of the application's connection.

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
