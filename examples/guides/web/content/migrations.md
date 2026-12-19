# Change the schema

Add a shelf location without losing the products already in your database.

## Add a column {#column}

In the shop, generate a migration and open the new file in `db/migrate`.

```bash
bin/grail generate migration AddShelfToProducts shelf:string
```

Read both directions before applying the file. Grail generated a nullable text column. That lets the warehouse record a location later, without inventing shelf numbers for existing products. The down direction drops the column and any locations you’ve entered.

## Apply and inspect {#apply}

```bash
bin/grail db:migrate
bin/grail db:generate --check
go test ./...
```

Look for `Shelf` on the generated product. A pointer lets you distinguish a missing location from the empty string. The existing form still accepts only name and inventory count. Add a field to the input and form together when you are ready to let people edit the location.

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

Continue with [your first delivery](/guides/getting-started#first-delivery) in the new `pgshop` directory. Repeat the test database preparation after each migration. The scaffold uses a 32-bit PostgreSQL integer for the count and a 64-bit SQLite integer. Check the domain input type before writing an import.
