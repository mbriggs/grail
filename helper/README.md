# Template helpers

Call a helper by its bare name in any `.grail` template. Named options come
after the other arguments.

```grail
{{ LinkTo("Edit", view.Paths.Edit(data.ID), class: ["btn", {active: data.Current}], data: {turbo_frame: "_top"}) }}

{% LinkTo(view.Paths.Show(data.ID), title: data.Name) do %}
	<strong>{{ data.Name }}</strong>
{% end %}

{{ NumberToCurrency(data.Price, unit: "€", precision: 0) }}
{{ Pluralize(data.Count, "review") }}, last one {{ TimeAgoInWords(data.CreatedAt) }} ago
```

The names and results follow Rails, so `number_to_currency` is
`NumberToCurrency`. The server rejects an unknown helper, an unknown option or
a value of the wrong type when it loads the template. `grail lint` also reports
event handlers such as `onclick`.

| Need | Helpers |
| --- | --- |
| Links and classes | `LinkTo`, `LinkToIf`, `LinkToUnless`, `MailTo`, `PhoneTo`, `SMSTo`, `ClassNames` |
| Files, on pages | `ImageTag`, `VideoTag`, `AudioTag`, `StylesheetLinkTag`, `FaviconLinkTag`, `PreloadLinkTag`, `AssetPath` |
| Numbers | `NumberToCurrency`, `NumberWithPrecision`, `NumberWithDelimiter`, `NumberToPercentage`, `NumberToHuman`, `NumberToHumanSize`, `NumberToPhone` |
| Text and lists | `SimpleFormat`, `Highlight`, `Truncate`, `Excerpt`, `WordWrap`, `Pluralize`, `SafeJoin`, `ToSentence` |
| On pages | `FormWith`, `FormTag`, `ButtonTo`, `CurrentPage`, `LinkToUnlessCurrent`, `CSRFMetaTags`, `ImportmapTags` |
| Live updates | `TurboStreamFrom`, `TurboButtonTo` |
| Untrusted HTML | `Sanitize`, `StripTags` |
| Tags and frames | `ContentTag`, `DomID`, `TurboFrameTag` |
| Time | `TimeTag`, `DistanceOfTimeInWords`, `TimeAgoInWords`, `RelativeTimeInWords` |

`data:` and `aria:` names use underscores or dashes. A list, group, number or
boolean in `data:` is written as JSON, which Stimulus values expect. Put a rare
attribute in `attrs:`, as in `attrs: {popovertarget: "menu"}`. Attributes that
hold a URL or code are rejected there. `LinkTo` accepts local paths and `http`,
`https`, `mailto`, `tel`, `sms` and `ftp` URLs.

## Change a helper

Embed `helper.Base` and declare a method with the same name. A page finds its
helpers through a `Helpers` method on the controller. A mailer, job or broadcast
uses `ApplicationHelper` alone, since it has no visitor.

```go
type ApplicationHelper struct{ helper.Base }

func (h ApplicationHelper) NumberToCurrency(n helper.Number, options ...helper.CurrencyOptions) (string, error) {
	if len(options) == 0 {
		euro := "€"
		options = []helper.CurrencyOptions{{Unit: &euro}}
	}
	return h.Base.NumberToCurrency(n, options...)
}

// PageHelper adds the helpers that need the current request, such as FormWith.
type PageHelper struct {
	web.RequestHelpers
	ApplicationHelper
}

func (c *ApplicationController) Helpers() PageHelper {
	return PageHelper{RequestHelpers: c.RequestHelpers()}
}
```

A method that takes named options ends with a struct whose type name ends in
`Options`. Go cannot overload a name, so the form that accepts a `do` block has
a `Block` suffix, as in `LinkToBlock`. Templates still write `LinkTo`.

## Differences from Rails

- `LinkTo` rejects URL schemes such as `javascript:`, and `TurboFrameTag` loads
  only paths in the same application.
- `PhoneTo` and `SMSTo` keep the plus of a number such as `+14165551234`.
- `SimpleFormat` leaves line breaks inside tags and `<pre>` alone.
- `ImageTag` needs `alt:` or `decorative: true`.
- `Sanitize` also removes images, classes, styles and links to local paths.
- `NumberToCurrency` keeps the minus sign on every nonzero amount it shows. With
  `significant: true`, Rails 8.1 shows -0.0001 as $0.00010.

## Find a Rails helper

Most other names match after a change of case, so `number_to_phone` is
`NumberToPhone`. An unknown name stops the template from loading.

| Rails | Grail |
| --- | --- |
| `link_to "x", product` | `LinkTo("x", view.Paths.Show(data.ID))`, since routes are declared in Go |
| `form_with`, `f.text_field` | `FormWith(data) do \|f\|`, `f.TextField` |
| `form_with url: "/search", method: :get` | `FormTag("/search", method: "get") do` |
| `f.phone_field`, `f.datetime_field` | `f.TelephoneField`, `f.DatetimeLocalField` |
| `f.collection_select` | `f.Select("category_id", data.Categories)`, with choices from `web.Options` |
| `f.collection_radio_buttons` | `f.RadioButtons("category_id", data.Categories)`, a fieldset named by the field's label |
| `fields_for` with nested rows | [Nested collections](../web/README.md#nested-collections) |
| `text_field_tag` and other controls without a form object | Write the `<input>` |
| `content_for`, `provide`, `yield :sidebar` | Embed `web.ViewContent`, then use `view.Append`, `view.Replace` and `view.Section` |
| `token_list` | `ClassNames` |
| `tag.div` | `ContentTag("div", "text")` |
| `dom_id(product)` | `DomID("product", data.ID)` |
| `mail_to "a@example.com"` | `MailTo("a@example.com", "")`. `PhoneTo` and `SMSTo` also take a label |
| `image_path`, `stylesheet_path` | `AssetPath` |
| `strip_links` | `StripTags`, which also removes other tags |
| `cache` | [`web.Fragment`](../web/README.md#database-backed-fragments) |
| `t`, `l` | Fields of a Go struct for each language, as in the [Store example](../examples/store/locale) |
| `render` | `{% render "shared/row", data %}` |
| `javascript_importmap_tags`, `javascript_include_tag` | `ImportmapTags` |
| `broadcasts_to`, `turbo_stream_from` | [Package turbo](../turbo/README.md), `TurboStreamFrom` |

These have no equivalent:

- `csp_meta_tag`. The policy allows the import map by its hash, so there is no nonce.
- `raw`, `html_safe`, `javascript_tag` and `escape_javascript`. Put scripts in
  files. A page's security policy blocks them inline.
- `sanitize` with your own `tags:` or `attributes:`. The list is fixed.
- `date_select`, `time_select` and their relatives. Use the browser's controls,
  such as `f.DateField`.
- `f.collection_check_boxes`, multiple selects, option groups,
  `time_zone_select` and `weekday_select`.
- `cycle`. Use CSS `:nth-child`.
- `atom_feed`, `auto_discovery_link_tag`, `picture_tag`, `image_submit_tag` and
  `debug`.

## Compare with Rails

[cases.txt](testdata/cases.txt) runs in both. After changing it, refresh the
expected output from a Rails 8.1 application with
`TZ=UTC bin/rails runner path/to/helper/testdata/rails.rb`.
