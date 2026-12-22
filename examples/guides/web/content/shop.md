# Build a stock tracker

Record deliveries and warn the person packing orders when stock runs low. This shop is a separate project from the blog.

## What you need {#requirements}

Use Go 1.27.5 or later, Git and a terminal on macOS or Linux. You’ll need a network connection for Go modules. SQLite runs inside the application.

Grail is in development. Start in a directory where you can create two sibling folders, `grail` for the framework and `shop` for your app. If you already have a checkout, start inside it and skip this block.

```bash
git clone https://github.com/mbriggs/grail.git
cd grail
```

## Create a shop {#create}

Prefer PostgreSQL? Follow [Start on PostgreSQL](/guides/migrations#postgresql) instead of the next two sections, then return to [your first delivery](#first-delivery). The rest of this tutorial works on either database.

Run the generator from the Grail checkout. Use a fresh shell without database or Grail environment overrides.

```bash
go run ./cmd/grail new --sqlite --module example.com/shop --source "$PWD" ../shop
cd ../shop
```

The module name gives your packages an import path. The source flag points the shop’s Go module at your local checkout. Keep that checkout in place. From here on, use the shop’s own `bin/grail` launcher.

## Give a product two fields {#scaffold}

A warehouse needs to know what’s on the shelf and how many units are left. Generate both fields together.

If two people will edit the same product, add `lock_version:integer` to the end of this command. The second person then sees a warning instead of overwriting the first. You can also [add it later](/guides/transactions#add-version) by hand.

```bash
bin/grail generate scaffold Product name:string inventory_count:integer
```

Open the file ending in `_create_products.sql` under `db/migrate`. The first half creates the table. The second half tells Grail how to undo it. The generator also wrote a controller, forms and a request test. Those files belong to your application. You can edit them.

```bash
bin/grail db:prepare
go test ./...
```

Preparation applies the SQL to `db/development.sqlite3` and reads the resulting schema to generate `domain/records.gen.go`. That file gives you the `Product` type and the methods to [save a record](/guides/records). The test uses a separate temporary database. Look for a passing result for `example.com/shop/web`.

## Enter your first delivery {#first-delivery}

Start the development server from the shop directory. If the blog is still running on port 3000, stop it first or add `--port 3001` to the command and open `http://127.0.0.1:3001/products` instead.

```bash
bin/grail server
```

Open [the product list](http://127.0.0.1:3000/products). Choose **New Product**. Enter **Enamel mug** for the name and **3** for the inventory count. Choose **Save Product**. The browser should show the saved name and count, along with a link to edit them.

Follow that request through three files. The products controller in `web/controllers/products/products_controller.go` reads the submitted fields. The save method in `domain/product/input.go` checks the input and writes the row. The browser follows a redirect to the product page, which renders `web/views/products/show.html.grail`.

## Flag low stock {#low-stock}

Leave the server running. In `web/views/products/show.html.grail`, insert this block immediately after the closing `</dl>` tag.

```grail
{% if data.InventoryCount < 5 %}
	<p>Low stock. Order more stock.</p>
{% end %}
```

Reload the product page. You should see the warning. Choose **Edit Product**, set the count to **5** and save. The warning should disappear. The condition only changes the display. The database still stores the exact count.

## Verify the change {#verify}

Stop the server with Ctrl+C. The generated request test exercises creation, editing and deletion. Run it again and check that the generated records still describe the database.

```bash
go test -count=1 -v ./web -run '^TestProducts$'
bin/grail db:generate --check
bin/grail lint
```

To reopen the shop, run `bin/grail server` again. Your mug is still there. Next, [explore the files you own](/guides/application-layout) or [try PostgreSQL](/guides/migrations#postgresql).
