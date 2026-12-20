# Change the schema

The warehouse wants to record where each product lives. The [shop](/guides/shop) already has five enamel mugs, and nobody has assigned them a shelf yet. Add a place to store the location and check that the mugs survive the change.

## Add a column {#column}

Stop the SQLite shop server. From the shop directory, generate a migration and check its status.

```bash
bin/grail generate migration AddShelfToProducts shelf:string
bin/grail db:migrate:status
```

Look for `down` beside the file ending in `_add_shelf_to_products.sql`. The generator wrote a file. The database still has its original columns.

Open the new file in `db/migrate`. Read both directions before applying it.

- Above the separator, `ADD COLUMN` gives each product a nullable text field. Existing products will have NULL for their shelf.
- Below it, `DROP COLUMN` removes the field. Rolling back would erase every shelf location entered since the migration.

If you see other pending migrations, read those too. The next command applies all pending migrations in version order.

## Apply and inspect {#apply}

```bash
bin/grail db:migrate
bin/grail db:migrate:status
bin/grail db:generate --check
go test ./...
```

The migration should now say `up`. In development, `db:migrate` also refreshes two files. Open them side by side.

| File | What changed |
| --- | --- |
| `db/schema.sql` | The definition of `products` includes a `shelf` column. |
| `domain/records.gen.go` | The `Product` struct has a `Shelf *string` field. A nil pointer represents SQL NULL. |

The check compares the generated code with what Grail would generate now. It leaves the files untouched. Commit the migration, snapshot and generated records together.

Start `bin/grail server`. Open [the product list](http://127.0.0.1:3000/products), choose **Enamel mug** and check that the count is still five. Choose **Edit Product**. You should still see only the name and count. Adding a database column leaves the [form’s list of editable fields](/guides/forms) alone.

## Let a seller assign a shelf {#edit}

The warehouse has found a spot for the mugs. Make three changes in `domain/product.go`. First, add this field to `ProductInput`. Both New and Edit use the same input.

```go
Shelf *string `form:"shelf" label:"Shelf"`
```

Next, find `Products.Create` in `ProductInput.Save`. Add this argument after the inventory count. `SetPtr` writes the text when the seller supplies a shelf and SQL NULL when the pointer is nil.

```go
Products.Shelf.SetPtr(in.Shelf),
```

Finally, find the line that assigns `row.InventoryCount`. Add this line immediately below it so a seller can move an existing product.

```go
row.Shelf = in.Shelf
```

Save the file. Once the server rebuilds, refresh the edit page. Enter **A7** in **Shelf**, save and open the edit page again. You should see **A7**. Clear the field, save and reopen it. The box is empty. Stop the server with Ctrl+C.

## Check what an empty box saved {#clear}

An empty string and SQL NULL look the same in the browser. The shop uses [RecordForm](https://pkg.go.dev/github.com/mbriggs/grail/web#RecordForm) for a complete edit. It expects the browser to send every control. Omitting `product[shelf]` makes the form invalid. Sending the field empty clears the `*string`, so the shop saves SQL NULL.

Open `web/products_test.go`. Add `"example.com/shop/domain"` to the imports. In `TestProducts`, add `values.Set("product[shelf]", "A7")` just after the call to `webtest.ExampleValues`. The test now creates a product on shelf A7 and edits its name.

After the assertion that checks for `"42"`, try both requests. Read the product after each one.

```go
shelf := func() *string {
	t.Helper()
	row, err := domain.Products.First(t.Context(), db)
	if err != nil {
		t.Fatal(err)
	}
	return row.Shelf
}
values.Del("product[shelf]")
post(path, values, 422)
if got := shelf(); got == nil || *got != "A7" {
	t.Fatal("an incomplete form changed the shelf")
}
values.Set("product[shelf]", "")
post(path, values, 303)
if shelf() != nil {
	t.Fatal("expected SQL NULL after clearing the shelf")
}
```

```bash
go test -count=1 -v ./web -run '^TestProducts$'
```

Try removing just the assignment to `row.Shelf` and run the test again. Creation still works. The edit leaves A7 in place, so the last assertion fails. Put the line back, run the test and commit the input change with its test.

## Change a migration that already ran {#history}

Once a teammate has applied this migration, give the next change its own file. Grail records the applied version. Editing the SQL for that version can leave a new database and your teammate’s database with different columns even though both report `up`.

You can [rehearse a rollback](/guides/reviews#rollback) on a disposable database. For a production change that removes data, plan how to restore the rows before you apply it.

## Start on PostgreSQL {#postgresql}

For a separate shop, use a local PostgreSQL role that can create databases and install matching client tools. From the Grail checkout, choose unused development and test database names.

```bash
go run ./cmd/grail new --module example.com/pgshop --source "$PWD" ../pgshop
cd ../pgshop
export DATABASE_URL=postgres:///pgshop_development
export GRAIL_APP_TEST_URL=postgres:///pgshop_test
bin/grail generate scaffold Product name:string inventory_count:integer
bin/grail db:prepare
DATABASE_URL="$GRAIL_APP_TEST_URL" bin/grail db:prepare
go test ./...
```

Continue with [your first delivery](/guides/shop#first-delivery) in the new `pgshop` directory. Repeat the test database preparation after each migration. The scaffold uses a 32-bit PostgreSQL integer for the count and a 64-bit SQLite integer. Check the domain input type before writing an import.
