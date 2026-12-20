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

Restart the server with `bin/grail server`. Open [the product list](http://127.0.0.1:3000/products), choose **Enamel mug** and check that the count is still five. Choose **Edit Product**. You should still see only the name and count. Adding a database column leaves the [form’s list of editable fields](/guides/forms) alone. Stop the server before continuing.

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
