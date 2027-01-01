# Route a request

Find the Go method that handles a URL, then move the product pages without editing their links one by one.

## Read the product routes {#map}

Open `web/resources.go` in the [shop](/guides/shop). Find the two lines that register products. If you have the [blog](/guides/getting-started) open instead, follow `pathPosts` to `posts.Actions`. Both controllers handle a request the same way.

```go
const pathProducts = "products"
web.NewRoutes(mux).Resources(pathProducts, "id", products.Actions(app, pathProducts))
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

To see every route your app registers, run `bin/grail routes`. Each line names the code that answers it. Add an address, such as `bin/grail routes /products/3`, to list only the routes that accept it.

## Follow a web request {#member}

Open a product. In `web/controllers/products/products_controller.go`, find the line that connects the page to `Show`.

```go
show := web.Page("products/show", web.WithID((*ProductsController).Show))
```

After the controller’s [filters](/guides/authentication#public-reads) run, [WithID](https://pkg.go.dev/github.com/mbriggs/grail/web#WithID) reads the path value named `id`. It passes a positive `int64` to `Show(ctx, id)`. The method looks up the product and returns it to `web/views/products/show.html.grail`.

To follow a request for `/products/3/edit`, look at `productForms` in the same file. `web.FormPages` calls `find` to fill the edit form. `Show` uses the same lookup and can add extra data for the detail page without changing Edit. [web.BindActions](/guides/application-layout#url) connects both pages to their routes.

Where does the rest of the request go? `ProductsController` embeds `ApplicationController`, which embeds [web.Controller](https://pkg.go.dev/github.com/mbriggs/grail/web#Controller). Inside the action, `c.Request` is the incoming `*http.Request` and `c.Query` holds the query parameters. Run `go doc github.com/mbriggs/grail/web.Controller` from the app directory to see the fields.

Try three addresses. Substitute your product’s number for 3.

- `/products/3?id=zero` still shows product 3. The action receives `3` from the path, and `c.Query.Get("id")` returns `"zero"`.
- `/products/zero?id=3` returns 404. The path value fails to parse, so `Show` never runs.
- `/products/98765` reaches `Show` and returns 404 unless you have product 98765.

To make the same requests in Go, [follow a request test](/guides/product-testing#handler) with [webtest.Session](https://pkg.go.dev/github.com/mbriggs/grail/web/webtest#Session). The client keeps its cookies between requests.

A valid ID says nothing about who can edit the product. If sellers have separate catalogs, look up the product within the current seller’s catalog. For a query that also checks the parent ID, see [nested reviews](/guides/nested-routes).

## Submit a change {#write}

Choose **Edit product** on a product you created. Inspect the form in your browser. Its action points to the product itself. The `/edit` suffix belongs to the page that displays the form.

An HTML form sends a POST for this edit. The hidden `_method` field tells the forms middleware to dispatch it as PATCH. The hidden `authenticity_token` lets the middleware check the submission before calling the action. Keep the shared form around your fields if you change the template. If you lose the token, `bin/grail server` shows a page that says why it refused the form.

Save the product. In the Network panel, look for the 303 response and its `Location` header. The browser follows that address with a GET. The address comes from `c.Paths.Show(row.ID)`.

## Move the collection {#move}

Try this in a local shop before you share any links. With `bin/grail server` running, change the value of `pathProducts` in `web/resources.go` from `"products"` to `"catalog"`. Save the file and open `/catalog` after the server rebuilds.

Select a product. Its link should start with `/catalog/`. Choose **Edit product** and save. You should still be under `/catalog`. The database table remains `products`, and the controller still renders the templates in `web/views/products`.

The old `/products` address now returns 404. This is why the generated test uses a literal address in `web/products_test.go`. If the test took its expected address from the router, it would miss a broken bookmark. Restore `"products"` and check that the original link works again.

## Expose fewer actions {#actions}

For a read-only collection, bind just Index and Show and remove the links to the forms. [Resources](https://pkg.go.dev/github.com/mbriggs/grail/web#Routes.Resources) skips actions with no handler. Removing only the buttons leaves the write routes open.

For a page that identifies one object without an ID, use [Resource](https://pkg.go.dev/github.com/mbriggs/grail/web#Routes.Resource). The [authentication generator](/guides/authentication) uses it for `/session`. The browser’s cookie identifies the session, so a reader never needs a session ID in the URL.
