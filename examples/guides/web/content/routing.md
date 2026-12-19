# Route a request

Connect a collection of products to a Go controller and follow an edit back to the right row.

## Read the route map {#map}

In `web/routes.go`, the scaffold passes a collection path, the wildcard name `id` and a set of actions to `Resources`. A GET for `/products/3/edit` selects Edit. A PATCH to `/products/3` selects Update. Register only the actions the application should expose.

## Parse the member ID {#member}

Open `web/controllers/products_controller.go`. The scaffold wraps the edit method with `web.WithID` before passing it to `web.Page`. The method receives an integer. A well-formed ID still needs an access check. In a multi-user shop, look up the row through the current user’s permitted products.

## Submit a change {#write}

Browsers submit HTML forms with GET or POST. The shared form emits hidden fields for the intended method and forgery token. Keep the forms middleware around the routes. To inspect a real edit, open the network panel and save a product. Follow the redirect to the detail page and confirm the count.
