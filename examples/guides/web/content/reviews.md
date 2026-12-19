# Load products with their reviews

Display the latest reviews under each product, including products that nobody has reviewed yet.

## Add a foreign key {#schema}

Start in the [shop](/guides/getting-started) with the server stopped. Add a table without adding a new screen.

```bash
bin/grail generate model Review product:references body:text
```

Read the new migration under `db/migrate`. The reference adds a required `product_id`, a foreign key to `products.id` and an index for looking up a product's reviews. The body is optional. A rating system could collect a score without a comment.

## Decide what happens on deletion {#deletion}

The generated foreign key blocks deleting a product while reviews refer to it. The original shop's Delete action expects to succeed. Without a policy change, deleting a reviewed product would return 500.

In this tutorial, a review belongs only to its product. **Deleting a product permanently deletes all its reviews.** Before applying the new migration, replace `REFERENCES "products" (id)` with the following clause. Keep the comma after it.

```sql
REFERENCES "products" (id) ON DELETE CASCADE
```

If your shop must retain reviews, keep the restrictive key and replace deletion with an archive action instead. Changing a migration that has already run does not update the database. Use a new migration for an existing installation.

```bash
bin/grail db:migrate
bin/grail db:generate --check
```

Open `domain/records.gen.go`. Look for the collection on `Product` and the pointer back to a product on `Review`. The database supplied the relationship. There is no second association declaration to maintain. The two tables belong in the same package here. For a separate consumer, consider a [read through a view](/guides/stock-view).

## Rehearse a rollback {#rollback}

Only do this in a disposable development shop, before adding any reviews or later migrations. Rolling back this migration **drops the reviews table and all its rows**. First confirm that the newest applied migration is `create_reviews` and that nothing is pending.

```bash
bin/grail db:migrate:status
```

Roll back one step. Look for `down` beside the reviews migration. In development Grail refreshes the schema snapshot and generated Go file. The review type and association disappear together.

```bash
bin/grail db:rollback --step 1
bin/grail db:migrate:status
```

The next command should fail with a pending migration. Use the same check in deployment to catch a missing step.

```bash
bin/grail db:check
```

Apply the pending migration again. This recreates the table, without recovering any dropped data. Check that the generated record is back before writing code that depends on it.

```bash
bin/grail db:forward --step 1
bin/grail db:check
bin/grail db:generate --check
```

## Load both sides {#preload}

Create `domain/reviews_test.go`. Insert two reviews for the mug and leave the plate alone. Ask for products by name and reviews by descending ID. With these sequential inserts, the larger ID belongs to the second review.

```go
package domain

import (
	"testing"

	"example.com/shop/db"
	"github.com/mbriggs/grail/record"
	"github.com/mbriggs/grail/testdb"
	_ "modernc.org/sqlite"
)

func TestReviewOwnership(t *testing.T) {
	ctx := t.Context()
	db := testdb.SQLite(t, database.Migrations)
	mug, err := (ProductInput{Name: "Mug", InventoryCount: 5}).Save(ctx, db, 0)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := Reviews.Create(ctx, db, Reviews.ProductID.Set(mug.ID)); err != nil {
		t.Fatal(err)
	}
	if _, err := Products.Destroy(ctx, db, mug.ID); err != nil {
		t.Fatal(err)
	}
	if anyLeft, err := Reviews.Exists(ctx, db); err != nil || anyLeft {
		t.Fatalf("remaining reviews: %v, error: %v", anyLeft, err)
	}
}

func TestProductReviews(t *testing.T) {
	ctx := t.Context()
	db := testdb.SQLite(t, database.Migrations)
	mug, err := (ProductInput{Name: "Mug", InventoryCount: 5}).Save(ctx, db, 0)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := (ProductInput{Name: "Plate", InventoryCount: 2}).Save(ctx, db, 0); err != nil {
		t.Fatal(err)
	}

	p, r := Products, Reviews
	_, err = r.InsertAll(ctx, db, []record.Row[Review]{
		{r.ProductID.Set(mug.ID), r.Body.Set("Great handle")},
		{r.ProductID.Set(mug.ID), r.Body.Set("Keeps tea warm")},
	}, record.InsertOptions[Review]{Strict: true})
	if err != nil {
		t.Fatal(err)
	}

	latest := p.Reviews.Order(r.ID.Desc()).Preload(r.Product)
	rows, err := p.Order(p.Name.Asc()).Preload(latest).All(ctx, db)
	if err != nil {
		t.Fatal(err)
	}
	if len(rows) != 2 || len(rows[0].Reviews) != 2 || len(rows[1].Reviews) != 0 {
		t.Fatalf("unexpected product list: %v", rows)
	}
	first := rows[0].Reviews[0]
	if first.Body == nil || *first.Body != "Keeps tea warm" || first.Product != &rows[0] {
		t.Fatal("wrong review order or product pointer")
	}
}
```

```bash
go test -count=1 -v ./domain -run '^TestReviewOwnership$'
go test -count=1 -v ./domain -run '^TestProductReviews$'
```

The product query determines which products appear. Grail then fetches the reviews for those product IDs together. The nested preload can reuse the product already in the result. Reading a field in the rendering loop never issues SQL.

## Change the question {#scope}

To show only reviews with a comment, filter the review collection before ordering it. Replace the `latest` declaration with this one.

```go
latest := p.Reviews.Where(r.Body.IsNotNull()).Order(r.ID.Desc()).Preload(r.Product)
```

Add a third review with a null body and run the test again. The bulk rows must have matching columns, so keep the body assignment explicit.

```go
{r.ProductID.Set(mug.ID), r.Body.Null()},
```

The mug still has two displayed comments. The plate still appears. Filtering a preload changes the related rows you receive. If the page should contain only reviewed products, filter the product query itself.

## Run on PostgreSQL {#postgresql}

In the [PostgreSQL shop](/guides/migrations#postgresql), repeat the migration steps and prepare the request test database. Copy the test, change `example.com/shop/db` to `example.com/pgshop/db`, replace the SQLite driver import with `"os"` and open the test database as follows in both tests.

```go
db := testdb.Postgres(t, os.Getenv("GRAIL_APP_TEST_URL"), database.Migrations)
```

Use a dedicated server with database creation privileges. Run the same test command.

## Reach a second table through a join {#through}

Imagine the packing team needs warehouses for each product, filtered by aisle. The aisle belongs to a placement, while the region belongs to a warehouse. Preload placements if the page needs to show the aisle. For a list of destinations, [inventory’s configuration](https://github.com/mbriggs/grail/blob/main/examples/sqlite/grail.json) names the owner table, the association to follow and the association from each placement to its warehouse.

Regenerate the records after changing that configuration. On the generated `WarehousesThroughPlacements` association, use `WhereThrough` for the aisle and `Order` for the region and warehouse code. Start with a read-only path. A writable link requires the database to identify a unique pair. Choose which side can change it. Keep these associations within one package. For an independent packing domain, consider a [stock view](/guides/stock-view).
