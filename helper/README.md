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
| Links and classes | `LinkTo`, `LinkToIf`, `LinkToUnless`, `PathWith`, `MailTo`, `PhoneTo`, `SMSTo`, `ClassNames` |
| Images | `ImageTag`. Off a page it takes a path or an HTTPS URL, not an asset name |
| Files, on pages | `VideoTag`, `AudioTag`, `StylesheetLinkTag`, `JavascriptIncludeTag`, `FaviconLinkTag`, `PreloadLinkTag`, `AssetPath` |
| Numbers | `NumberToCurrency`, `NumberWithPrecision`, `NumberWithDelimiter`, `NumberToPercentage`, `NumberToHuman`, `NumberToHumanSize`, `NumberToPhone` |
| Text and lists | `SimpleFormat`, `Highlight`, `Truncate`, `Excerpt`, `WordWrap`, `TextOr`, `Pluralize`, `SafeJoin`, `ToSentence` |
| On pages | `FormWith`, `FormTag`, `FieldsFor`, `Fields`, `HiddenFieldTag`, `HiddenFields`, `ButtonTo`, `CurrentPage`, `LinkToUnlessCurrent`, `CSRFMetaTags`, `ImportmapTags` |
| Live updates | `TurboStream`, `TurboStreamFrom`, `TurboButtonTo` |
| Untrusted HTML | `Sanitize`, `StripTags` |
| Tags and frames | `ContentTag`, `DomID`, `TurboFrameTag` |
| Time | `TimeTag`, `DistanceOfTimeInWords`, `TimeAgoInWords`, `RelativeTimeInWords` |

`data:` and `aria:` names use underscores or dashes. A list, group, number or
boolean in `data:` is written as JSON, which Stimulus values expect. Nil writes nothing,
and neither does a blank `turbo_confirm`, so one button can ask only when it has a question. Put a rare
attribute in `attrs:`, as in `attrs: {popovertarget: "menu"}`. Attributes that
hold a URL or code are rejected there. `LinkTo` accepts local paths and `http`,
`https`, `mailto`, `tel`, `sms` and `ftp` URLs.

Join text and numbers with `+`, as in `title: "Edit " + data.Name`. The result is
escaped like any other text. A condition can be a value, as in
`required: data.ID == 0`. Two values of one type compare too, as in
`current: tab.Name == data.Tab`, and two numbers can use `<` or `>`. Pointers and times
are refused, since equal ones can differ in Go. Joining text after `?q=` stops the template from
loading, because an `&` in it would change the URL. Use `PathWith` instead.
[Keep a list's filters](#keep-a-lists-filters) shows it.

A field that can be null needs no method of its own. Pass it to a helper as it is. Nil
text counts as blank. For another positional argument, check it first, because
nil there fails the page and says which argument it was. `TextOr` supplies words for a
missing value.

```grail
{{ TextOr(data.SKU, "No SKU") }}
{% if data.Artist != nil %}{{ LinkTo(TextOr(data.Artist.Name, "Artist"), ArtistPath(data.Artist)) }}{% end %}
```

Here `ArtistPath` takes a `domain.Artist`, and `data.Artist` is a pointer to one.

To put something between the items of a list, name the index of the loop too. It counts
from zero.

```grail
Sources: {% for i, source in data.Sources %}{% if i > 0 %}, {% end %}{{ LinkTo(source.Name, source.URL) }}{% end %}
```

If you already have the items as text or HTML, `SafeJoin(data.Tags, ", ")` is shorter. It
escapes text and keeps HTML from other helpers.

## Style your forms

A [ControlRenderer](../web/form_renderer.go) decides how every control is written.
Set one for the whole application where the controller declares its helpers.

```go
func (c *ApplicationController) Helpers() PageHelper {
	return PageHelper{RequestHelpers: c.RequestHelpers().WithRenderer(controls)}
}

func controls(c web.Control) (template.HTML, error) {
	if c.IsInput() {
		c.Class = []any{"input", c.Class}
	}
	return c.HTML()
}
```

Change the control and return `c.HTML()`, wrap that HTML, or write your own from
`c.Field`. Labels, errors, buttons and whole rows go through it too, so check
`c.Kind`. For one form, pass `renderer: view.LargeControls()`, a method that
returns a `web.ControlRenderer`. To write a control yourself, read its name, value
and limits with `c.Attribute("name")`. Write what `c.Unchecked()` returns before a
check box, and keep the `aria-invalid` and `aria-describedby` in `c.Aria`.

To add controls, embed `web.FormBuilder` in your own type and declare a helper
that yields it. A helper named for one builder covers one kind of form, so wrap
`FormWithBlock` as well as `FormTagBlock` if you need both. [Campfire's PanelForm](../examples/campfire/web/helpers/forms.go)
adds an icon beside an input, a sliding switch and a save button.

```grail
{% PanelForm(view.ProfilePath(), method: "patch", scope: "user") do |f| %}
	{% f.Actor("person.svg") do %}{{ f.TextField("name", value: data.Name) }}{% end %}
	{{ f.Save("Save profile") }}
{% end %}
```

`f.Rows()` writes every field the form declares, each with its label and error.
If you draw the rows yourself, start with `f.Errors()`. It also lists a mistake in a field
that the page didn't send, which otherwise shows nowhere.
`f.Row("name")` writes one. To choose the control yourself, put it in a block.

```grail
{% f.Row("email") do %}{{ f.EmailField("email") }}{% end %}
```

Give a row a `hint:` to show help under its control. The control names the hint
and any error in `aria-describedby`, in both forms of `Row`. A blank hint writes
nothing. Text is escaped, and HTML from another helper is kept.

```grail
{{ f.Row("slug", hint: "Left blank, it follows the name.") }}
{% f.Row("password", hint: "At least 12 characters.") do %}{{ f.PasswordField("password") }}{% end %}
```

The label comes from the field. Pass `text:` to say something else.

```grail
{{ f.Row("name", text: "Family name") }}
```

A component can draw one control its own way and leave the rest of the form alone.
`f.WithRenderer` returns a builder for the same form that writes through another
function. The name, value, choices and error are the ones the form gives any control.

```go
func (Components) Toggle(f web.FormBuilder, name string) (template.HTML, error) {
	return f.WithRenderer(func(c web.Control) (template.HTML, error) {
		c.Class = "toggle"
		box, err := c.HTML()
		if err != nil {
			return "", err
		}
		return helper.Element("span", box, helper.Attrs{Class: "track"})
	}).CheckBox(name)
}
```

Return what the control returns, since it also carries the hidden ID of a nested row.
Call `f.Error` and `f.Label` on the original builder, or they go through your function too.

A renderer that lays out rows itself reads `c.Parts`, which has the finished
`Label`, `Control`, `Hint` and `Error`, and puts them in `c.Body`.

```go
case "row":
	rest, err := helper.Element("div", c.Parts.Control+c.Parts.Hint+c.Parts.Error, helper.Attrs{Class: "field-control"})
	if err != nil {
		return "", err
	}
	c.Body = c.Parts.Label + rest
```

To write a control that Grail doesn't have, pass your helper the field. It has the
name, value, error and choices, and `Attrs` adds the ID and descriptions to the
attributes a page gave.

```go
func (Components) Combobox(field web.Field, options ...ComboboxOptions) (template.HTML, error) {
	var o ComboboxOptions
	if len(options) > 0 {
		o = options[0]
	}
	value := field.Value
	if field.Unset() {
		value = "" // A new record's number starts at 0, which is no choice.
	}
	return helper.Element("input", "", field.Attrs(o.Attrs), "role", "combobox", "name", field.Name, "value", value)
}
```

```grail
{% f.Row("size", hint: "Pick one") do %}{{ Combobox(f.Field("size")) }}{% end %}
```

A component that takes the whole builder passes its own value on with
`f.Field(name, web.FieldOptions{Value: o.Value})`. That fills in a `FormTag` form. On a
`FormWith` form it fails, since the value could hide what a visitor just typed.

If a page repeats a form, give each row an ID: `f.Row("name", id: key)`, or `for: key`
on the block form. The hint and error take theirs from it.

An unknown field name stops the page. On a `FormWith` form that includes files, which
you declare with [`Form.File`](../web/README.md#files-and-secrets).

Generated pages write all their controls this way, so one renderer restyles them.
A message about the whole page, such as a failed sign-in, is plain markup in its
template.

An app generated earlier has a `shared/_fields` partial that ignores a renderer.
Replace each `render "shared/fields"` with `{{ f.Rows() }}`, then delete
`shared/_fields`, `_field` and `_errors` once nothing renders them.

## Write a component

A component is a helper that takes a block. When its parts belong in several
places, declare each one as a `helper.Slot` and yield a pointer to the struct.

```go
type Toolbar struct{ Title, Actions helper.Slot }

type ToolbarOptions struct{ helper.Attrs }

func (Components) ToolbarBlock(o ToolbarOptions, block func(*Toolbar) (template.HTML, error)) (template.HTML, error) {
	bar := &Toolbar{}
	if _, err := block(bar); err != nil {
		return "", err
	}
	title, err := bar.Title.Element("h2", helper.Attrs{Class: "title"})
	if err != nil {
		return "", err
	}
	actions, err := bar.Actions.Element("div", helper.Attrs{Class: "actions"})
	if err != nil {
		return "", err
	}
	return helper.Element("div", title+actions, o.WithDefaults(helper.Attrs{Class: "row"}))
}
```

```grail
{% Toolbar(class: "tools") do |bar| %}
	{% bar.Title do %}All products{% end %}
	{% bar.Actions(id: "actions") do %}{{ LinkTo("New", view.Paths.New()) }}{% end %}
{% end %}
```

A misspelled slot stops the template from loading. Filling a slot twice, or
writing anything outside the slots, fails when the page renders. Slots are
optional. `Filled` is true even for an empty block, so a page can remove a
fallback. `Element` writes the slot with the attributes the page gave it, or
nothing for an absent or blank slot. `Body` is the HTML
alone, and fails if the page gave attributes, since it would lose them. `Content`
returns both, for a component that writes its own link. Use a method that
adds to a list for a part that repeats, and a plain block if there is one part.

- `o.WithDefaults(own)` joins classes and adds each attribute the caller left out.
  A caller removes a default with `attrs: {disabled: false}` or `attrs: {"aria-label": false}`.
- A type with a `CheckLiteral` method refuses a wrong name when the template loads, even in
  a branch that is rarely shown. See [names that can be wrong](#check-names).
- `helper.Escape(v)` escapes text and keeps another helper's HTML.
- A field whose type ends in `Options`, or is `helper.Attrs`, takes a group:
  `Menu("Account", panel: {class: "wide"})`. Its names and types are checked too.

To write the markup in a template, embed it beside the Go code and load it with
`web.LoadViews`. Its receiver has the helpers the template can call, and
`{{ data.Title.Element("h2", class: "title") }}` prints a slot. `{{ data.Title }}`
prints its body. [Stockroom's ui package](../examples/store/ui/ui.go)
does this, and any application can import such a package. These templates hold no
request, so pass in what they need. The development server rebuilds after an edit
inside the application. Restart it after editing a module elsewhere on disk.

### Check names

A misspelled icon or button style should not wait for someone to open the page. Give the
name its own type.

```go
type Icon string

func (i Icon) CheckLiteral() error {
	if _, ok := icons[i]; !ok {
		return fmt.Errorf("no icon named %q", string(i))
	}
	return nil
}
```

A helper or an option that takes an `Icon` then checks each value written in a template
once, when the template loads. An option left out isn't checked, but `icon: ""` is. Only
look at the value, since no page or request exists yet.

A value from Go isn't checked, so the helper still handles an unknown one. It must have
the type `Icon` already. If you change a helper from `string` to `Icon`, also change
the Go fields that templates pass to it.

## Send values with a button

`params:` become hidden fields. A list repeats its name, nil sends nothing, and `form:`
sets attributes on the form around the button.

```grail
{{ ButtonTo("Take out", view.Paths.Show(data.ID), method: "patch", params: {featured: "0", place: data.Place}) }}
{{ ButtonTo("Delete", path, method: "delete", data: {turbo_confirm: "Sure?"}, form: {data: {keeps_edits: true}}) }}
```

A visitor can change these values, so check them as you would any other form field. When Go decides the
whole button, return `helper.ButtonOptions` and pass it on, as in
`ButtonTo(data.Label, data.Path, data.Options)`. Its `Content` puts an icon before the label.

## Keep a list's filters

A search form drops every filter that it has no control for. Repeat them from the
list's own address, and change that address for the page links.

```grail
{% FormTag(view.Paths, method: "get") do |f| %}
	{{ HiddenFields(data.Path(), except: ["q", "page"]) }}
	{{ f.SearchField("q", value: data.Search) }}
{% end %}
{{ LinkTo("Next", PathWith(data.Path(), {page: data.Next})) }}
```

Here `data.Path()` builds the address from filters the action has already checked. Nil in
`PathWith` removes a value.

To search while someone types, load the results in a frame and submit the form after a
short pause. The form keeps working without the script.

```js
// web/assets/controllers/search_controller.js
import { Controller } from "@hotwired/stimulus"

export default class extends Controller {
  submit() {
    clearTimeout(this.waiting)
    this.waiting = setTimeout(() => this.element.requestSubmit(), 200)
  }

  disconnect() {
    clearTimeout(this.waiting)
  }
}
```

```grail
{% FormTag(view.Paths, method: "get", data: {controller: "search", action: "input->search#submit", turbo_frame: "results"}) do |f| %}
	{{ HiddenFields(data.Path(), except: ["q", "page"]) }}
	{{ f.SearchField("q", value: data.Search) }}
{% end %}
{% TurboFrameTag("results") do %}...{% end %}
```

Keep the form outside the frame, or a reply would replace the field while someone types in it.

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

If other Go code already calls a plain function, list it instead of writing a method
that calls it.

```go
func (ApplicationHelper) Funcs() helper.Funcs {
	return helper.Funcs{"ArtistName": catalog.ArtistName, "ArtistPath": paths.Artist}
}
```

Templates check their arguments like any other helper's. A name that Grail or your
helper already uses stops the template from loading, so replace a helper with a method.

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
| `form_with url: "/search", method: :get` | `FormTag("/search", method: "get") do \|f\|` |
| `form_with url:, scope: :user` | `FormTag(path, scope: "user") do \|f\|`, then `f.TextField("name", value: data.Name)` |
| `fields_for :author`, `fields :author` | `FieldsFor(data.Author) do \|f\|`, or `Fields(scope: "author") do \|f\|` without a form object |
| `ActionView::Helpers::FormBuilder`, `default_form_builder` | [Style your forms](#style-your-forms) |
| `f.phone_field`, `f.datetime_field` | `f.TelephoneField`, `f.DatetimeLocalField` |
| `f.collection_select` | `f.Select("category_id", data.Categories)`, with choices from `web.Options` |
| `f.collection_radio_buttons` | `f.RadioButtons("category_id", data.Categories)`, a fieldset named by the field's label |
| `fields_for` with nested rows | [Nested collections](../web/README.md#nested-collections) |
| `text_field_tag`, `check_box_tag` | `Fields() do \|f\|`, then `f.TextField("q")` |
| `hidden_field_tag` | `HiddenFieldTag("version", data.Version)` |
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
| `javascript_importmap_tags` | `ImportmapTags` |
| `javascript_include_tag "room"` | `JavascriptIncludeTag("room.js")`, which loads a module |
| `turbo_stream.replace "status"` | `TurboStream("replace", "status") do`, as [change part of a page](../web/README.md#change-part-of-a-page) shows |
| `button_to ..., params:, form:` | `ButtonTo(..., params: {place: 2}, form: {class: "inline"})` |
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
