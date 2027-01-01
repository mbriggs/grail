# Add shelves and parcels

The shop has five enamel mugs and nowhere to record their shelf. Add a shelf to each product and check that the shop still has all five mugs.

## Add a column {#column}

Stop the [SQLite shop](/guides/shop) server. From the shop directory, generate a migration and check its status.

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

Start `bin/grail server`. Open [the product list](http://127.0.0.1:3000/products), choose **Enamel mug** and check that the count is still five. Choose **Edit product**. You should still see only the name and count. Adding a database column leaves the [form’s list of editable fields](/guides/product-forms#binding) alone.

## Let a seller assign a shelf {#edit}

The warehouse has found a spot for the mugs. Make two changes in `domain/product/input.go`. First, add this field to `Input`. Both New and Edit use the same input.

```go
Shelf *string `form:"shelf" label:"Shelf"`
```

Next, find `Input.apply`. Add this line after the assignment to `row.InventoryCount`. The same method fills a new product and updates a loaded one.

```go
row.Shelf = in.Shelf
```

Save the file. Once the server rebuilds, refresh the edit page. Enter **A7** in **Shelf**, save and open the edit page again. You should see **A7**. Clear the field, save and reopen it. The box is empty. Stop the server with Ctrl+C.

## Check what an empty box saved {#clear}

An empty string and SQL NULL look the same in the browser. The shop uses [RecordForm](https://pkg.go.dev/github.com/mbriggs/grail/web#RecordForm) for a complete edit. It expects the browser to send every control. Omitting `product[shelf]` makes the form invalid. Sending the field empty clears the `*string`, so the shop saves SQL NULL.

Open `web/products_test.go`. The request test already imports `domain` and supplies a `record.DB`. In `TestProducts`, add `values.Set("product[shelf]", "A7")` just after the call to `webtest.ExampleValues`. The test now creates a product on shelf A7 and edits its name.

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
location := values.Clone()
location.Del("product[shelf]")
post(path, location, 422)
if got := shelf(); got == nil || *got != "A7" {
	t.Fatal("an incomplete form changed the shelf")
}
location.Set("product[shelf]", "")
post(path, location, 303)
if shelf() != nil {
	t.Fatal("expected SQL NULL after clearing the shelf")
}
```

```bash
go test -count=1 -v ./web -run '^TestProducts$'
```

Try removing just the assignment to `row.Shelf` and run the test again. The assignment is shared by creation and editing. The test fails at the edit page because A7 was never stored, then at the first shelf check. Put the line back, run the test and commit the input change with its test.

## Change a migration that already ran {#history}

Once a teammate has applied this migration, give the next change its own file. Grail records the applied version. Editing the SQL for that version can leave a new database and your teammate’s database with different columns even though both report `up`.

You can [rehearse a rollback](/guides/reviews#rollback) on a disposable database. For a production change that removes data, plan how to restore the rows before you apply it.

## Give each parcel a unique barcode {#barcodes}

Two packers can scan the same parcel before either of them saves it.
Even if both forms check that the barcode is available, one of those
writes must fail. Put the rule in the database with a unique index.

Try this in either shop. Stop the server first. For PostgreSQL, keep
`DATABASE_URL` and `GRAIL_APP_TEST_URL` set as in
[Start on PostgreSQL](#postgresql).

```bash
bin/grail generate scaffold Parcel \
    barcode:string:uniq depot:string:index manifest:bigint \
    weight:float scanned_at:datetime lock_version:integer
bin/grail db:migrate
if [ -n "$GRAIL_APP_TEST_URL" ]; then
    DATABASE_URL="$GRAIL_APP_TEST_URL" bin/grail db:prepare
fi
go test -count=1 -v ./web -run '^TestParcels$'
```

Look for `--- PASS: TestParcels`. If the test skipped the database
requests, [prepare the PostgreSQL test database](#postgresql) and rerun
the test in the same terminal.

Open the file ending in `_create_parcels.sql` in `db/migrate`. Look for
`CREATE UNIQUE INDEX` on the barcode and `CREATE INDEX` on the depot.
Many parcels can pass through the same depot. The second index helps
the database find them.

Start [the server](/guides/shop#first-delivery) and open
[/parcels/new](http://127.0.0.1:3000/parcels/new). Save a parcel with
these values.

| Field | Value | Why this type fits |
| --- | --- | --- |
| Barcode | `0071` | A string keeps the leading zeros. |
| Depot | `West` | A string identifies the same location on many parcels. |
| Manifest | `4294967296` | A `bigint` fits a whole number beyond the range of a PostgreSQL `integer`. |
| Weight | `0.25` | A `float` suits an approximate measurement in kilograms. |
| Scanned at (UTC) | December 18, 2026 at 14:30 | A `datetime` records the instant of the scan. |

The parcel page shows `2026-12-18T14:30:00Z`. The final `Z` means UTC.
Choose **Edit parcel**. The [time field](/guides/product-forms#time) still shows
14:30, even if your computer uses a different time zone.

Open the new parcel form again. Use the same values with a weight of
`0.75`. When you save, look for **Barcode is already in use.** The form
keeps the new weight. Change just the barcode to `0072` and save.

Now edit the second parcel. Change its barcode back to `0071`. After the
error, open the parcel again from the list. Its barcode is still `0072`.
The generated `parcelResult` function in `domain/parcel/input.go` recognizes this
index conflict and adds the error to the barcode field. The controller
redisplays the form with status 422. Other database errors still reach
the [request logger](/guides/reporting).

## Catch two edits to the same parcel {#stale}

One packer corrects the weight while another changes the depot. Both
opened the form when the parcel weighed `0.75` kg. What happens if the
second packer sends that old weight back?

1. Open **Edit parcel** for `0072` in two tabs.
2. In the first tab, change the weight to `0.5` and save.
3. In the second tab, change only the depot to `North` and save.

The second tab shows your unsaved values, `North` and `0.75`. The shop
rejected that edit with HTTP 409. Choose **Review the latest version**.
The saved parcel still shows `West` and the corrected weight of `0.5`.
Change the depot to `North` again and save. This time you keep both edits.

The scaffold added a hidden `version` field because you included
`lock_version:integer`. The update checks the version and advances it
in the same statement. A [transaction](/guides/transactions#stale) alone
cannot tell how long a packer has had the page open. If you use a
[read replica](/guides/replicas#reload), check which database serves
the reload link.

## Keep a carrier’s exact rate {#rate}

A carrier quotes a price per gram and gives the quote a UUID. A small
rounding error on each gram adds up across a truckload. Use a decimal
for the price and keep the carrier’s reference separate from the shop’s
own integer ID.

Stop the server. Run these commands in either shop. On PostgreSQL,
keep [both database URLs](#postgresql) set in this terminal.

```bash
bin/grail generate scaffold Rate reference:uuid:uniq price:decimal
bin/grail db:migrate
if [ -n "$GRAIL_APP_TEST_URL" ]; then
    DATABASE_URL="$GRAIL_APP_TEST_URL" bin/grail db:prepare
fi
go test -count=1 -v ./web -run '^TestRates$'
```

Look for `--- PASS: TestRates`. If you see `--- SKIP: TestRates` and
then `PASS`, Go finished without running the database requests. Set
`GRAIL_APP_TEST_URL` to the test database, then repeat the preparation
and test commands above.

Restart [the server](/guides/shop#first-delivery) and open
[/rates/new](http://127.0.0.1:3000/rates/new). Enter
`10AC3268-A6AB-4D35-BD42-8BBC09D2E68F` and `0.0123456789012345678900`.
Save the rate, then choose **Edit rate**. The reference is lowercase.
The price reads `0.01234567890123456789`. Only the trailing zeros have gone.

Open the new rate form again. Use the lowercase reference and try `1e3`
as the price. The form asks for a decimal without an exponent. Change
the price to `0.02`. This time the shop recognizes the same reference
and rejects the duplicate quote. Try the same check with
[two clerks who open the form before either saves](/guides/product-testing#two-clients).

Check the migration in `db/migrate`. PostgreSQL uses `uuid` and `numeric`.
The SQLite scaffold stores both values as text to preserve every digit.
That affects ordering. As text, `10` sorts before `2`. If you need to
sort or sum amounts in cents, use `cents:bigint`. When adding an exact
rate to an existing SQLite table, use `:decimal` in the migration.
It stores text just like the scaffold. SQLite’s `:numeric` type can
round a value as it stores it.

## Start on PostgreSQL {#postgresql}

Grail needs PostgreSQL 18 or newer. Use a local role that can create databases and install matching client tools. Choose unused development and test database names. Each test that calls `testapp.Records(t)` gets a private database on the same server, so the server must be one you only use for development. Run these commands from the Grail checkout.

The PostgreSQL shop lives in `pgshop`. Both shops use the module name `example.com/shop` so you can copy tests between them. Keep the projects in separate directories and run commands inside the shop you want to use.

```bash
go run ./cmd/grail new --module example.com/shop --source "$PWD" ../pgshop
cd ../pgshop
export DATABASE_URL=postgres:///pgshop_development
export GRAIL_APP_TEST_URL=postgres:///pgshop_test
bin/grail generate scaffold Product name:string inventory_count:integer
bin/grail db:prepare
DATABASE_URL="$GRAIL_APP_TEST_URL" bin/grail db:prepare
go test ./...
```

Continue with [your first delivery](/guides/shop#first-delivery) in the new `pgshop` directory. Repeat the test database preparation after each migration. The scaffold uses a 32-bit PostgreSQL integer for the count and a 64-bit SQLite integer. Check the domain input type before writing an import.
