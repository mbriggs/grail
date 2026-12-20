# Count one product in two warehouses

The north warehouse reports four mugs. The south warehouse reports five. A clerk spots a broken mug in the north warehouse. How do you correct one count when both rows have the same product ID?

## Choose a composite primary key {#key}

The [shop](/guides/shop) needs one current count per product at each warehouse. A warehouse holds many products. Each product can sit in several warehouses. Together, `warehouse` and `product_id` identify one row. That pair is a **composite primary key**.

If you need a history of counts, give each count its own ID. That way you can record the same product at the same warehouse twice. Here the clerk replaces the previous count.

Stop the development server and generate a migration from the shop directory.

```bash
bin/grail generate migration CreateStockChecks
```

Replace the contents of the new file ending in `_create_stock_checks.sql` under `db/migrate`. The SQL works on SQLite and PostgreSQL.

```sql
CREATE TABLE stock_checks (
    warehouse TEXT NOT NULL,
    product_id BIGINT NOT NULL REFERENCES products(id) ON DELETE CASCADE,
    units BIGINT NOT NULL CHECK (units >= 0),
    PRIMARY KEY (warehouse, product_id)
);

---- create above / drop below ----

DROP TABLE stock_checks;
```

The primary key prevents a second row for the same pair. The foreign key requires an existing product. Deleting the product removes its counts at every warehouse. Deleting a count leaves the product in the catalog.

```bash
bin/grail db:migrate
bin/grail db:generate --check
```

Open `domain/records.gen.go` and search for `func (opsStockCheck) Find(`. Look at the last two arguments. Grail uses the column order you gave in `PRIMARY KEY`. For `Find`, `Update` and `Destroy`, pass the warehouse name first and the product ID second. Go checks the types of both arguments.

## Correct one count {#correct}

Save this test as `domain/stock_checks_test.go`. On PostgreSQL, [check the test role](/guides/records#postgresql), import `github.com/mbriggs/grail/record` instead of `github.com/mbriggs/grail/record/sqlite` and use `record.RelationOf`.

The clerk updates north, then asks for south first. `Key` groups the two values for each row. `RelationOf` exposes the full query API for the collection. With no explicit sort, `FindMany` returns the rows in the order you requested.

```go
package domain

import (
	"database/sql"
	"errors"
	"testing"

	"example.com/shop/internal/testapp"
	"github.com/mbriggs/grail/record/sqlite"
)

func TestStockChecks(t *testing.T) {
	ctx := t.Context()
	db := testapp.Database(t)
	mug, err := Products.Create(ctx, db, Products.Name.Set("Mug"), Products.InventoryCount.Set(9))
	if err != nil {
		t.Fatal(err)
	}

	checks := StockChecks
	count := func(warehouse string, units int64) {
		t.Helper()
		_, err := checks.Create(ctx, db,
			checks.Warehouse.Set(warehouse), checks.ProductID.Set(mug.ID), checks.Units.Set(units))
		if err != nil {
			t.Fatal(err)
		}
	}
	count("north", 4)
	count("south", 5)
	if _, err := checks.Update(ctx, db, "north", mug.ID, checks.Units.Set(3)); err != nil {
		t.Fatal(err)
	}

	southKey := checks.Key("south", mug.ID)
	northKey := checks.Key("north", mug.ID)
	rows, err := sqlite.RelationOf(checks.Collection).FindMany(ctx, db, southKey, northKey)
	if err != nil {
		t.Fatal(err)
	}
	if len(rows) != 2 {
		t.Fatalf("got %d counts, want 2", len(rows))
	}
	if rows[0].Warehouse != "south" || rows[0].Units != 5 ||
		rows[1].Warehouse != "north" || rows[1].Units != 3 {
		t.Fatalf("expected south 5 and north 3, got %s %d and %s %d",
			rows[0].Warehouse, rows[0].Units, rows[1].Warehouse, rows[1].Units)
	}

	if _, err := checks.Destroy(ctx, db, "north", mug.ID); err != nil {
		t.Fatal(err)
	}
	if _, err := checks.Find(ctx, db, "north", mug.ID); !errors.Is(err, sql.ErrNoRows) {
		t.Fatalf("north after deletion: %v", err)
	}
	south, err := checks.Find(ctx, db, "south", mug.ID)
	if err != nil || south.Units != 5 {
		t.Fatalf("south after deletion: %d mugs, error %v", south.Units, err)
	}
	product, err := Products.Find(ctx, db, mug.ID)
	if err != nil || product.InventoryCount != 9 {
		t.Fatalf("shop stock: %d mugs, error %v", product.InventoryCount, err)
	}
}
```

```bash
go test -count=1 -v ./domain -run '^TestStockChecks$'
```

The test should pass. South still has five mugs and north has three. The last two lookups show what happens when the shop stops tracking mugs at the north warehouse.

## Send the correction to the wrong warehouse {#check}

Change `"north"` to `"south"` in the call to `checks.Update` and rerun the test. Both names are valid. The database accepts the update. The test fails because south now has three mugs and north still has four. Restore `"north"` and run the test again.

The shop still lists nine mugs for sale. The clerk recorded a count without changing `products.inventory_count`. If a correction should also change what customers can buy, write both changes in [one transaction](/guides/transactions).
