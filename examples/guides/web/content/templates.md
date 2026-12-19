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
