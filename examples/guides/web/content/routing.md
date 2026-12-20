# Route a request

Find the Go method that handles a URL, then move the product pages without editing their links one by one.

## Read the product routes {#map}

Open `web/routes.go` in the [shop](/guides/shop). Find the two lines that register products.

```go
const pathProducts = "products"
web.NewRoutes(mux).Resources(pathProducts, "id", controllers.Products(application(db), pathProducts))
```

The router uses the first `pathProducts` to match incoming requests. The controller uses the same value to build outgoing links. The name `id` tells the router where to put the product number for the action to read.

The method matters as much as the address. A GET for `/products/3` reads the row. A DELETE at that same address asks the shop to remove it. Here are the actions the scaffold registers.

| Method | Path | Action |
| --- | --- | --- |
| GET | `/products` | Index |
| GET | `/products/new` | New |
| POST | `/products` | Create |
| GET | `/products/3` | Show |
| GET | `/products/3/edit` | Edit |
| PATCH or PUT | `/products/3` | Update |
| DELETE | `/products/3` | Destroy |

The number 3 stands for an actual product ID. Try `/products/new`. Go’s `http.ServeMux` picks the more specific path, so `new` opens a blank form even though it also fits in the space for an ID.

## Parse the member ID {#member}

In `web/controllers/products_controller.go`, look for `web.WithID` around the edit action. It reads the path value named `id` and passes a positive `int64` to the method. Two different mistakes can produce a 404.

- At `/products/zero/edit`, the value fails to parse. The edit method never runs.
- At `/products/98765/edit`, the value parses. The lookup returns no row unless you have product 98765.

A valid ID says nothing about who can edit the product. If sellers have separate catalogs, look up the product within the current seller’s catalog. For a query that also checks the parent ID, see [nested reviews](/guides/nested-routes).

## Submit a change {#write}

Choose **Edit Product** on a product you created. Inspect the form in your browser. Its action points to the product itself. The `/edit` suffix belongs to the page that displays the form.

An HTML form sends a POST for this edit. The hidden `_method` field tells the forms middleware to dispatch it as PATCH. The hidden `authenticity_token` lets the middleware check the submission before calling the action. Keep the shared form around your fields if you change the template.

Save the product. In the Network panel, look for the 303 response and its `Location` header. The browser follows that address with a GET. The address comes from `c.Paths.Show(row.ID)`.

## Move the collection {#move}

Try this in a local shop before you share any links. With `bin/grail server` running, change the value of `pathProducts` in `web/routes.go` from `"products"` to `"catalog"`. Save the file and open `/catalog` after the server rebuilds.

Select a product. Its link should start with `/catalog/`. Choose **Edit Product** and save. You should still be under `/catalog`. The database table remains `products`, and the controller still renders the templates in `web/views/products`.

The old `/products` address now returns 404. This is why the generated test uses a literal address in `web/products_test.go`. If the test took its expected address from the router, it would miss a broken bookmark. Restore `"products"` and check that the original link works again.

## Expose fewer actions {#actions}

For a read-only collection, bind just Index and Show and remove the links to the forms. [Resources](https://pkg.go.dev/github.com/mbriggs/grail/web#Routes.Resources) skips actions with no handler. Removing only the buttons leaves the write routes open.

For a page that identifies one object without an ID, use [Resource](https://pkg.go.dev/github.com/mbriggs/grail/web#Routes.Resource). The [authentication generator](/guides/authentication) uses it for `/session`. The browser’s cookie identifies the session, so a reader never needs a session ID in the URL.
