# Reject invalid stock counts

Show a validation error next to the field, keep the seller’s other changes and confirm that the database still holds the last good count.

## Choose who owns the rule {#owner}

A stock count of zero means the shelf is empty. In this shop a negative count means someone made a mistake. A store that tracks backorders might choose a different rule.

Open `domain/product/input.go` in the [tutorial shop](/guides/shop). Replace the existing Validate method with this one. The scaffold already imports the model package.

```go
func (in Input) Validate() model.Errors[domain.Product] {
	var errs model.Errors[domain.Product]
	errs.Require(domain.Products.Name, in.Name, "Name is required.")
	if in.InventoryCount < 0 {
		errs.AddCode(domain.Products.InventoryCount,
			"negative_stock", "Enter zero or more.")
	}
	return errs
}
```

The generated column identifies the field. The code `negative_stock` can stay the same if you change the wording. Return the whole collection here so the form can show both problems at once. When returning a Go error from a write, use `errs.Err()` so an empty collection becomes nil.

## Try a rejected edit {#edit}

Start `bin/grail server` if you stopped it after the tutorial. If it’s running, [wait for the new build](/guides/application-layout#reload). Open a saved product, choose **Edit Product** and enter a new name and a count of **-1**. Save. The form should retain both edits and show **Enter zero or more.** beside the count. The response has status 422. Return to the product list and open the original name. Its stored count has not changed.

The controller checks the input to redisplay the submitted form. The save method checks the rule again because a command or worker can call it without a form. Keep validation free of writes and network calls. If other applications can modify this table directly, add a database constraint too.

## Change the order on one page {#layout}

In `web/views/products/new.html.grail`, replace the call to `shared/fields` with these lines to ask for the count first.

```grail
{% render "shared/errors", data %}
{% render "shared/field", data.Field("inventory_count") %}
{% render "shared/field", data.Field("name") %}
```

Use the name from the form tag. An unknown name fails when the page renders. The shared field partial keeps the label, control and error together. Try a negative count and check that the name survives. Edit still uses the original order. Restore the loop before adding more fields so they appear automatically.

## Follow a field through the form {#binding}

In `domain/product/input.go`, find `InventoryCount` on `Input`. The tag `form:"inventory_count"` names the field. The tag `label:"Inventory count"` supplies the text the seller sees.

Look for `productFields` in `web/controllers/products/products_controller.go`. [RecordForm](https://pkg.go.dev/github.com/mbriggs/grail/web#RecordForm) matches each tagged input field to a product column at startup. The root `product` gives the count its HTML name, `product[inventory_count]`. The controller gets the row ID from the route. A submitted ID cannot select another product through this form.

Try changing just the label to **Units on hand**. Once the server rebuilds, refresh New and Edit. Both now use that label. Inspect the field in your browser. Its name is still `product[inventory_count]`. Restore the label before continuing.

Open the edit form again. Clear the name, type **five** in the count field and save. You should see **Name is required.** and **Enter a whole number.** The form keeps the word you typed. Try **-1** in its place and watch just the second message change.

| Count | Who checks it? | Result |
| --- | --- | --- |
| `five` | `web.RecordForm` | The form can’t convert the text to an integer. |
| `-1` | `Input.Validate` | The shop rejects a negative count. |
| `0` | Both | Enter a name and the shop can save a count of zero. |

Look at `f.Valid(in.Validate())` in the controller. The form combines conversion errors with the issues from your rule. When a field fails conversion, the form shows only the conversion error for that field. Other fields still get their own messages.

What if the seller clears a field? The count needs a number. For an optional field, `RecordForm` turns a blank control into a nil pointer. The [shelf exercise](/guides/migrations#clear) tests the difference between clearing a control and leaving it out of the request.

For a partial edit, [Selection.Apply](https://pkg.go.dev/github.com/mbriggs/grail/params#Selection.Apply) keeps the old value of any omitted field. By default, a blank number, date or boolean clears its pointer. A blank string supplies a pointer to `""`. A [JSON update](/guides/partial-updates) can send `null` to clear a pointer explicitly.

How do you tell an unchecked box from a setting the seller never saw? Put a hidden input with value `0` before the checkbox. Give both the same name and set the checkbox value to `1`. Call [WithCheckboxes](https://pkg.go.dev/github.com/mbriggs/grail/params#Selection.WithCheckboxes) on the selection. Grail reads `0` as off and the pair `0`, `1` as on. A blank value is invalid. Leave both controls out to keep the setting unchanged.

In `web/views/shared/_fields.html.grail`, each control has a label and a place for its error. For a rule that applies to the whole product, use `errs.AddBase(code, message)`. The template shows it in the summary above the fields.

## Choose a different input shape {#input}

For a complete edit form, keep the scaffold’s `Input`. The same tags supply the controls on New and Edit and select what the server reads on save. Adding a [shelf column](/guides/migrations#column) to the database leaves it out of both forms.

For a request with its own fields, such as a search form, put `form` tags on the input struct. [params.Tagged](https://pkg.go.dev/github.com/mbriggs/grail/params#Tagged) reads only fields declared directly on that struct. It ignores fields promoted from an embedded struct. For labelled record controls, use [web.RecordForm](https://pkg.go.dev/github.com/mbriggs/grail/web#RecordForm). Leave server-owned values such as the current user untagged. Set those after authorizing the request.

If two actions share a struct but allow different edits, give each action its own [params.Permit](https://pkg.go.dev/github.com/mbriggs/grail/params#Permit) selection. [Campfire registration](https://github.com/mbriggs/grail/blob/main/examples/campfire/web/controllers/authentication/registration_controller.go) accepts an email address on ordinary sign-up. Once the visitor has verified an address, the server supplies it and the form can change only the name, password and photo.

## Record a delivery day or a scan time {#time}

A seller promises delivery on March 1. Use `deliver_on:date` for that
promise. March 1 stays March 1 wherever the customer opens the form.

For the [depot scan](/guides/migrations#barcodes), use
`scanned_at:datetime`. The scaffold adds `control:"timestamp"` to a
`time.Time` field and puts **UTC** in its label. The browser sends
`2026-12-18T14:30` without a time zone. Grail reads that as 14:30 UTC.
To schedule pickup at 14:30 **in Toronto**, you also need the
[depot’s time zone](/guides/calendar#clock).

On PostgreSQL, `datetime` creates a `timestamptz` column. Use
`timestamp` for a column that stores no time zone. Both generated forms
use UTC and reject values that need more than six fractional digits.
SQLite uses `DATETIME` and `TIMESTAMP` and accepts up to nine digits.

## Keep the scanner’s precision {#scanner}

A scanner sends a reading just before midnight on February 29. It
includes a UTC offset and six fractional digits. The browser’s date
picker only accepts three digits, so send the reading from a test.

In the [parcel shop](/guides/migrations#barcodes), open
`web/parcels_test.go`. Add this line just after
`values := webtest.ExampleValues(t, page, "parcel")`.

```go
values.Set("parcel[scanned_at]", "2024-02-29T23:40:30.123456-04:00")
```

Find the two calls to `client.Get` for `path` and `path+"/edit"`.
Replace those two lines with these checks.

```go
webtest.AssertText(t, client.Get(path, 200), "2024-03-01T03:40:30.123456Z")
edit := client.Get(path+"/edit", 200)
webtest.AssertValue(t, edit, "parcel[scanned_at]", "2024-03-01T03:40:30.123456")
```

```bash
go test -count=1 -v ./web -run '^TestParcels$'
```

[params.Timestamp](https://pkg.go.dev/github.com/mbriggs/grail/params#Timestamp)
converts the reading to March 1 in UTC. The parcel page displays the
`Z`. The edit form labels the field **UTC** and uses a text box so a
packer can save a new weight without rounding the scan time.

Try shortening just the expected edit value to `.123`. The check names
`parcel[scanned_at]` even if another field happens to contain the value
you expected. Restore all six digits and run the test again.

## Edit several rows together {#children}

The warehouse sells mugs in packs. A seller changes the size of a carton and adds a barcode to a tray in the same form. How does the server know which pack owns the barcode?

Follow the [inventory editor](https://github.com/mbriggs/grail/blob/main/examples/sqlite/README.md#edit-pack-sizes). In `product[packs_attributes][73][units]`, the number 73 groups the controls in one row. The row’s hidden `id` identifies a saved pack. Neither number proves the pack belongs to this product.

1. Load the product the seller can edit, with its packs and their barcodes. Give [ChildRecordForm](https://pkg.go.dev/github.com/mbriggs/grail/web#ChildRecordForm) a tagged input type and a row limit. The [pack form](https://github.com/mbriggs/grail/blob/main/examples/sqlite/packs.go) accepts up to 32 rows.
2. Call `Parse` with the product’s packs. For each pack, call `Bind` with its own barcodes, even when the seller selects **Remove pack**. The editor rejects a barcode ID from a different pack with 409. Omitting a saved pack leaves it alone.
3. Check the product’s validation errors before writing anything. On success, save each changed row through its parent’s association with [ChildWrites](https://pkg.go.dev/github.com/mbriggs/grail/record#ChildWrites).`Sync`. Use one transaction so the pack sizes and barcodes change together.

In the [browser test](https://github.com/mbriggs/grail/blob/main/examples/sqlite/testdata/locations.mjs), the seller enters `12x` for the first pack size and `02x` for the tray’s barcode. The form keeps both entries and marks both errors. Correcting them to `12` and `0022` saves both packs. The leading zeroes matter, so the [barcode input](https://github.com/mbriggs/grail/blob/main/examples/sqlite/barcodes.go) uses a string.

## Translate one error {#translate}

A seller asks for French instructions. Start with the negative count. Leave the rule in the domain and translate its code where the controller prepares the response.

In `web/controllers/products/products_controller.go`, add this import.

```go
"github.com/mbriggs/grail/model"
```

Find `if !f.Valid(in.Validate()) {` in `ProductsController.save`. Both Create and Update call this method. Insert the following as the first statement inside that block. Calling [Localize](https://pkg.go.dev/github.com/mbriggs/grail/web#Form.Localize) after validation lets the form rebuild its messages from the issues it just collected.

```go
f.Localize(func(issue model.Issue) string {
	if issue.Matches(domain.Products.InventoryCount, "negative_stock") {
		return "Saisissez zéro ou plus."
	}
	return ""
})
```

Save the controller and submit the invalid count again. Look for **Saisissez zéro ou plus.** Then clear the product name and resubmit. The name still gets its original English message. `Matches` checks both the column and the code. An empty translation falls back to the issue’s message.

This exercise changes the message for everyone. You can leave it in place for the rest of the shop walkthrough. To return to English, remove the `f.Localize` call and the model import.

In a multilingual application, choose a supported language once per request. Give the form a translator for that language, translate labels and set the layout’s `lang` attribute too. Include the chosen language in [shared card keys](/guides/cards#sharing). Stockroom keeps its word choices in [a small locale package](https://github.com/mbriggs/grail/tree/main/examples/store/locale).

## Let each seller choose a language {#locale}

Stockroom tests this next change with [two simultaneous editors](https://github.com/mbriggs/grail/blob/main/examples/store/locale_test.go). One edits Coffee in English. The other edits Thé with `?locale=fr-CA`. Both submit a negative count. Each sees the message in the language of their own form. Follow the locale through the form action when you reproduce this. A global translator can change while the other request is still running.

## Choose a related record {#choices}

For a short list of categories, keep the generated `category_id` binding and change how the editor displays it. The [inventory example](https://github.com/mbriggs/grail/blob/main/cmd/grail/testdata/inventory_controller.go) uses an Item scaffold with `category:references`. In the controller, replace `web.FormPages` with `web.FormPagesWith` and pass `(*ItemsController).editor` as the last argument.

The editor receives the context, the current Item and the form. Use the saved name in the heading and the form value in the input. A rejected rename then leaves both visible. The current Item is zero for a new record.

The editor reads the categories in display order. Give each `web.Option` the ID as its string value and the name as its label. Call `f.Select(domain.Items.CategoryID, choices)` and return the form and any error. The existing partial renders a select. Keep the database check in the input’s save method. Someone can submit an ID the page never offered.

Try an invalid count after another user adds a category. The rejected page should offer the new category and keep your selection. A value that has disappeared stays visible as the submitted ID. For large or private catalogs, scope the query to the seller and use a search page when a full list would be too expensive.

## Add a choice that isn’t a column {#command}

A seller ticks **Notify subscribers** for one save. The choice belongs to that request, so the product has no column for it. `web.RecordForm` requires a column for every tagged field and stops the server at startup if one is missing. Keep the product fields in `Input` and read this one yourself. The example assumes a scaffold with `lock_version:integer` and a [job queue](/guides/restocks#install).

Give the controller a field for the choice and give the editor page its own type. Replace `web.FormPages` with `web.FormPagesWith` and pass the editor as the last argument.

```go
type ProductsController struct {
	controllers.ApplicationController
	notify bool
}

type productEditor struct {
	web.Form[domain.Product]
	Notify bool
}

var productForms = web.FormPagesWith("products", (*ProductsController).find, productFields, (*ProductsController).editor).WithConflict(record.ErrStale)

func (c *ProductsController) editor(_ context.Context, _ domain.Product, f web.Form[domain.Product]) (productEditor, error) {
	return productEditor{Form: f, Notify: c.notify}, nil
}
```

Grail copies the controller for each request, so `notify` starts false every time. The copy is shallow. Keep submitted values in plain fields. A map, slice or pointer set at startup is shared by every request.

Read the choice at the top of `save`, before `productFields`. The editor also runs on GET, when nothing has been submitted, so don’t read the form there.

```go
if values := c.Request.PostForm["notify"]; id != 0 && len(values) > 0 {
	notify, err := params.Checkbox(values)
	if err != nil {
		return web.InvalidInput(err)
	}
	c.notify = notify
}
```

Only the edit form offers the choice, so `id != 0` ignores it on Create. A request without the field means no. A malformed value returns 400. Then replace the call to `in.Save`.

```go
save := in.Save
if c.notify {
	save = in.SaveAndNotify
}
row, err := save(ctx, c.DB, id, version)
```

`SaveAndNotify` goes beside `Save` in the domain. `Notices` is a queue you declare as in [the restock guide](/guides/restocks#sale). Both writes use `tx`, so neither survives without the other. On PostgreSQL, declare `version` as `int32`.

```go
func (in Input) SaveAndNotify(ctx context.Context, db record.DB, id, version int64) (domain.Product, error) {
	return record.Transaction(ctx, db, func(tx record.Tx) (domain.Product, error) {
		row, err := in.Save(ctx, tx, id, version)
		if err != nil {
			return domain.Product{}, err
		}
		return row, Notices.Enqueue(ctx, tx, Notice{ProductID: row.ID, Name: row.Name})
	})
}
```

Saving with nothing changed still succeeds, so it still sends a notice. Compare the version before and after if you want to skip that case.

Save the control as `web/views/products/_notify.html.grail`. Add `{% render "products/notify", data.Notify %}` to `edit.html.grail` twice, above the save button and inside the disabled fieldset.

```grail
<div class="field">
	<input type="hidden" name="notify" value="0">
	<input type="checkbox" id="notify" name="notify" value="1"{% if data %} checked{% end %}>
	<label for="notify">Notify subscribers</label>
</div>
```

In a request test, tick the box and submit a count of `twelve`. [AssertChecked](https://pkg.go.dev/github.com/mbriggs/grail/web/webtest#AssertChecked) confirms the rejected page kept the choice. [AssertControlValue](https://pkg.go.dev/github.com/mbriggs/grail/web/webtest#AssertControlValue) reads the hidden version and the unsaved values on a conflict page.

## Keep an existing file {#optional-file}

For a combined name and photo edit, include a `*multipart.FileHeader` in the input. Submit a multipart form and use [Selection.ApplyMultipart](https://pkg.go.dev/github.com/mbriggs/grail/params#Selection.ApplyMultipart). Leaving the chooser empty preserves the old value. Start with a nil file pointer, update the name and replace the stored photo only when a new file arrives. Read it before the request ends. Use an explicit remove action for deletion.

The [portrait form](/guides/portrait) has a different contract. Uploading a new image is the only reason to submit it, so it requires one file.
