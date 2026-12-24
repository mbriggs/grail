# Render HTML

Follow a product from a Go method to the browser. Then use the browser console to check the HTML the shop would send to a panel on the packing desk.

## Read the page data {#data}

Open a product in the [shop](/guides/shop). The page shows two names. The heading links to **Products**. Below it you’ll see the name you gave the product, such as **Enamel mug**. Where does each one come from?

In `web/controllers/products/products_controller.go`, find the call to `web.Page` that pairs `"products/show"` with `Show`. The method returns a `domain.Product`. In `web/views/products/show.html.grail`, that product is called `data`.

```grail
<dt>Name</dt><dd>{{ data.Name }}</dd>
```

Use the exported Go field name even when the database column is lowercase. Grail checks the field against the return type of `Show`. Keep names as plain strings so the template can escape them for their position in the HTML.

If you use Neovim, the [Grail Tree-sitter plugin](https://github.com/mbriggs/grail/blob/main/tools/tree-sitter-grail/README.md#neovim) highlights Grail expressions alongside HTML. The editor can recognize `data.Name` as an expression. The server checks whether `Name` exists on the product.

## Recover from a typo {#reload}

Stop the development server. Change `data.Name` to `data.Nmae` in the
product template, save the file and run `bin/grail server`.

Open [/products](http://127.0.0.1:3000/products). Even the list returns
HTTP 503. The products controller loads its pages together, and one of
them failed to compile. The page names `products/show.html.grail`, the
line and the misspelling `Nmae`. The terminal reports **template rejected**
with the same details.

Leave the server running. Correct the spelling, save and reload. Open
the mug. Try the same typo again and reload. The error returns instead of
the last working page, so an old page never looks current.

Fix the spelling and change the label from **Name** to **Product name**.
Reload to see the new label, then restore the original line.
This recovery works in [development](/guides/application-layout#reload).
The production server checks its embedded templates at startup.

## Find the heading {#heading}

Open `web/views/layouts/application.html.grail`. The layout reads `view.Heading` from the controller. Look for the assignment to `c.Heading` in `products.Actions`. The same heading appears above the list, the details and both forms.

In the layout, `{{ data }}` marks where the rendered page goes. That explains why the layout can wrap a list and a single product without knowing which fields either one has.

## Share the form {#partials}

The new and edit pages write the same fields. `FormWith` supplies the action, method and hidden values. The block supplies the visible fields and button.

```grail
{% FormWith(data) do |f| %}
	{{ f.Rows() }}
	{{ f.Submit("Save Product") }}
{% end %}
```

The block keeps the page’s `data` and adds `f`, which writes the controls. `f.Rows()` writes every field on `Input` with its label and [validation error](/guides/forms#binding). `f.Row("name")` writes just one. For full control of the markup on one page, call `f.Label("name")`, `f.TextField("name")` and `f.Error("name")`.

To give every form in the shop your own classes or markup, [write a renderer](https://github.com/mbriggs/grail/blob/main/helper/README.md#style-your-forms). It applies to New, Edit and the sign-in pages.

When two pages need more in common than the fields, move the markup into a partial. A file named `web/views/products/_form.html.grail` is rendered with `{% render "products/form", data %}`. Omit the leading underscore and the suffix.

## Reuse the product page inside a frame {#frames}

The packing desk has space for a product panel. A visitor opening its URL directly still needs navigation. Serve both responses from Show so the permission check and product lookup stay together.

In `web/controllers/products/products_controller.go`, replace the line that declares `show` with this one. Leave `c.LoadViews` and `web.BindActions` alone. Both already use `show`.

```go
show := web.Page("products/show", web.WithID((*ProductsController).Show)).InFrame(
	func(domain.Product) string { return "product_panel" })
```

Wrap the entire body of `web/views/products/show.html.grail` in this element. Replace the comment with the existing markup, including the form.

```html
<turbo-frame id="product_panel" data-turbo="false">
	<!-- Existing product markup -->
</turbo-frame>
```

When the server finishes rebuilding, visit the mug’s detail page. It still has the shop heading. In the browser console on that page, request the panel.

```javascript
const panel = await fetch(location.href, {headers: {"Turbo-Frame": "product_panel"}})
console.log(panel.headers.get("Vary"), await panel.text())
```

The response includes the frame and product details. The application layout and its heading disappear. Try `another_panel` instead and the layout comes back. The server includes `Turbo-Frame` in `Vary` so caches can distinguish these requests. Anyone can supply the header. Keep the same access checks for both.

So far you have made the request by hand. Add [Turbo](https://turbo.hotwired.dev/handbook/frames) to let the page make it.

```bash
bin/grail generate javascript
```

The command adds an import map and your script to the layout, and allows scripts from `/assets/`. It leaves ordinary links and forms alone. Now append this panel to `web/views/products/index.html.grail`. Use the ID of a product in your shop.

```html
<turbo-frame id="product_panel" src="/products/1" data-turbo="false">Loading…</turbo-frame>
```

Open the product list. The mug’s details appear below the table without its layout. Turbo fetched `/products/1`, found the frame with the same ID and moved its contents into the page.

`data-turbo="false"` lets the browser handle the panel’s links and forms, so they load a full page. Without it, Turbo would look for `product_panel` in each response and report missing content on the edit page. If you want to edit inside the panel, remove the attribute, wrap the edit page in the same frame, keep its form token inside and use the page’s `Render` method when returning validation errors.

## Choose a fixed layout {#layouts}

To give every product page the same navigation, copy the application layout to `web/views/layouts/products.html.grail` and edit the copy. Grail looks for the layout named after `ProductsController` first, then falls back to the application layout. Keep `{{ data }}` where the page should appear.

For a single page, chain `.WithLayout("layouts/guest")` on its registration and create `web/views/layouts/guest.html.grail`. Grail requires that file when it loads the views. Use `.WithoutLayout()` for a page that always returns a fragment.
