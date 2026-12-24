# Find your way around

Follow an edit through the shop and learn which files you can change. If you built the blog, follow the same steps with posts instead of products.

## Start with a URL {#url}

Suppose a seller wants to change how a product looks. Open a product in the [shop](/guides/shop) and choose **Edit Product**. If the address ends in `/products/3/edit`, you have two clues. The collection is `products` and the action is `Edit`. The number identifies one row.

Start in `web/resources.go`. Search for `pathProducts`. The call to `Resources` connects that address to `products.Actions`. Follow the function into `web/controllers/products/products_controller.go`.

Look for [web.BindActions](https://pkg.go.dev/github.com/mbriggs/grail/web#BindActions). Each entry in `web.Methods` connects one action to its handler. Follow `Edit` to `productForms.Edit.Run`. The call to `web.FormPages` uses `find` to load one product. The call to `c.LoadViews` registers the edit template alongside the other pages.

In `web/routes.go`, `Routes` builds the application controller once. Add a shared dependency to `ApplicationController` and initialize it before `registerResources`. Each resource receives a copy. The stylesheet is one example. Its [asset snapshot](/guides/assets) serves the same files that the layout links to.

Where you go next depends on what the seller wants to change.

| Change | File in the shop |
| --- | --- |
| Restyle all pages | `web/assets/app.css`. Restart the server to embed the change. |
| Rename the save button on the edit page | `web/views/products/edit.html.grail` |
| Change how every form looks, including its errors | `Helpers` in `web/controllers/application_controller.go`. Give it a [renderer](https://github.com/mbriggs/grail/blob/main/helper/README.md#style-your-forms). |
| Change a field label on both forms | `Input` in `domain/product/input.go` |
| Change the heading link on every page that uses the layout | `web/views/layouts/application.html.grail` |
| Check what happens after a save | `web/products_test.go` |

Try changing **Save Product** to **Save changes** in the edit template while `bin/grail server` is running. Reload the edit page, then open **New Product** from the list. Only the edit page should have the new label. Restore the button text before continuing.

## See a change in the browser {#reload}

Now change the label on `Input.InventoryCount` to **Units on hand** in `domain/product/input.go`. Save the file and refresh both forms. The first request waits for the new build. They share the input type, so both labels change. Restore the original label.

The development server checks templates on each request. A change to Go source, `go.mod`, `go.sum` or `grail.json` triggers a build. When you edit [queries.sql](/guides/review-report#generate), Grail regenerates the query code first. You still run [migrations](/guides/migrations) yourself.

If the first build fails, leave the terminal open. Fix the Go or SQL
error and save the file. Grail tries again. Refresh the page to see the result.

If the build succeeds but the product list returns 503, look for a
[template error](/guides/templates#reload). Correct the field or markup
and refresh the page.

When a later build fails, the page shows the compiler error until you
fix it. With `--worker`, Grail builds both programs before replacing either one.

These updates run when `GRAIL_ENV` is unset or set to `development`. To keep one build running while you edit, start it with `bin/grail server --no-reload`.

## Keep a rule near the write {#domain}

A seller enters a count of minus one. Should the shop accept it? Answer that question in `Input.Validate` in `domain/product/input.go`. The controller can use the result to mark the field on the form. A command that imports a delivery can use the same rule without knowing anything about HTTP.

The controller's job is to decide how to respond. A failed edit returns the submitted values and an explanation. A successful edit redirects to the product. The [form guide](/guides/forms) walks through both outcomes.

If every writer must obey the rule, including someone running SQL directly, add a database constraint too. A low-stock warning belongs in a template because it only changes what readers see.

## Know which files to edit {#ownership}

The scaffold wrote the controller and tests so you could change them. The same is true of the templates and `domain/product/input.go`. You don’t run the scaffold again to add a field.

Grail replaces `domain/records.gen.go` when you regenerate records. To add a column, [write a migration](/guides/migrations#column) under `db/migrate`. Review the generated changes alongside the SQL and commit both. A teammate can then build the Go packages before applying the migration locally.

## Decide when to add a package {#packages}

Start with `domain`. A second screen for the same products can call the same Go functions. A second package makes sense when another part of the business needs its own rules.

For example, packing staff need to see which products they can ship. They don't need to edit stock. A [SQL view](/guides/stock-view) can give the packing package just the rows and columns it needs. Keep foreign keys in the database. Set `"associations": true` on a records package to generate associations between its records.

Suppose you scaffold a review form with `product:references`. Look in `domain/review/input.go` for the check that the product exists. The input can import both packages when another package owns products.

The input checks the product and saves the review in one transaction. If a seller can review only certain products, narrow the lookup in `Save`. A product ID alone tells you nothing about the seller’s access.

The [stock report exercise](/guides/stocktake) shows how to change an input without rebuilding the generated records. The [reviews exercise](/guides/reviews) shows how to enable associations.
