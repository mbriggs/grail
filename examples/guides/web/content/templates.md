# Render HTML

Change the product page without repeating its navigation or form markup.

## Read the page data {#data}

The show action supplies one product. Use the exported Go field name in a template expression. Grail checks the expression against the action’s data type when loading the view.

```html
<dt>Name</dt><dd>{{ data.Name }}</dd>
```

Try changing Name to a field that does not exist. Watch the development server log on reload. Correct the field before continuing. HTML escaping depends on where the value appears, so keep values as plain strings.

## Share the form {#partials}

The new and edit pages render the same field partial. The outer form supplies the action, method and hidden values. The block supplies the visible fields and button.

```html
{% render "shared/form", view.FormFor(data) do %}
	{% render "shared/fields", data %}
	<button>Save Product</button>
{% end %}
```

The partial lives at `web/views/shared/_form.html.grail`. Omit the underscore and suffix in the render call. Put site-wide navigation in `web/views/layouts/application.html.grail` so it appears on both pages.

## Reuse the product page inside a frame {#frames}

The packing desk has space for a product panel. A visitor opening its URL directly still needs navigation. Serve both responses from Show so the permission check and product lookup stay together.

In `web/controllers/products_controller.go`, replace the line that declares `show` with this one. Keep `show.Run` and the call to `LoadViews` in place.

```go
show := web.Page("products/show", web.WithID((*ProductsController).Show)).InFrame(
	func(domain.Product) string { return "product_panel" })
```

Wrap the entire body of `web/views/products/show.html.grail` in this element. Replace the comment with the existing markup, including the form.

```html
<turbo-frame id="product_panel">
	<!-- Existing product markup -->
</turbo-frame>
```

Restart the server after changing Go code. Visit the mug’s detail page. It still has the shop heading. In the browser console on that page, request the panel.

```javascript
const panel = await fetch(location.href, {headers: {"Turbo-Frame": "product_panel"}})
console.log(panel.headers.get("Vary"), await panel.text())
```

The response includes the frame and product details. The application layout and its heading disappear. Try `another_panel` instead and the layout comes back. The server includes `Turbo-Frame` in `Vary` so caches can distinguish these requests. Anyone can supply the header. Keep the same access checks for both.

This exercise checks the server response. The generated shop has no Turbo client to swap elements automatically. If you add one, keep form tokens inside the frame and use the same page’s `Render` method when returning validation errors.

## Choose a fixed layout {#layouts}

For a sign-in page with its own navigation, chain `.WithLayout("layouts/guest")` on the page registration and create `web/views/layouts/guest.html.grail`. Start from the application layout and keep `{{ data }}` where the page should appear. Grail checks that the layout exists when loading the views. Use `.WithoutLayout()` for a page that always returns a fragment.
