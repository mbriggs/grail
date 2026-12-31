# Reject invalid stock counts

Show a validation error next to the field, keep the seller’s other changes and confirm that the database still holds the last good count.

## Choose who owns the rule {#owner}

A stock count of zero means the shelf is empty. In this shop a negative count means someone made a mistake. A store that tracks backorders might choose a different rule.

Open `domain/product/input.go` in the [tutorial shop](/guides/shop). Replace the existing Validate method with this one. The scaffold already imports the model package.

```go
func (in Input) Validate() model.Errors[domain.Product] {
	var errs model.Errors[domain.Product]
	errs.Require(domain.Products.Name, in.Name, "Name is required.")
	errs.MaxLength(domain.Products.Name, in.Name, 100, "Use at most 100 characters.")
	if in.InventoryCount < 0 {
		errs.AddCode(domain.Products.InventoryCount,
			"negative_stock", "Enter zero or more.")
	}
	return errs
}
```

`MaxLength` counts characters, not bytes. [The other rules](https://pkg.go.dev/github.com/mbriggs/grail/model#Errors) check a minimum length, a pattern, a list of allowed values and a range. After `Require`, they add nothing to a field that already has a problem, so the seller reads one message at a time. For anything else, write an `if` and add the issue yourself, as with the count.

The generated column identifies the field. The code `negative_stock` can stay the same if you change the wording. Return the whole collection here so the form can show both problems at once. When returning a Go error from a write, use `errs.Err()` so an empty collection becomes nil.

## Try a rejected edit {#edit}

Start `bin/grail server` if you stopped it after the tutorial. If it’s running, [wait for the new build](/guides/application-layout#reload). Open a saved product, choose **Edit product** and enter a new name and a count of **-1**. Save. The form should retain both edits and show **Enter zero or more.** beside the count. The response has status 422. Return to the product list and open the original name. Its stored count has not changed.

The controller checks the input to redisplay the submitted form. The save method checks the rule again because a command or worker can call it without a form. Keep validation free of writes and network calls. If other applications can modify this table directly, add a database constraint too.

## Change the order on one page {#layout}

In `web/views/products/new.html.grail`, replace `{{ f.Rows() }}` with these lines to ask for the count first.

```grail
{{ f.Errors() }}
{{ f.Row("inventory_count") }}
{{ f.Row("name") }}
```

Use the name from the form tag. An unknown name fails when the page renders. `f.Row` keeps the label, control and error together. `f.Errors` shows the messages that belong to no single field. Try a negative count and check that the name survives. Edit still uses the original order. Restore `{{ f.Rows() }}` before adding more fields so they appear automatically.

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

Look at `f.AddErrors(in.Validate())` in the controller. The form combines conversion errors with the issues from your rule. When a field fails conversion, the form shows only the conversion error for that field. Other fields still get their own messages.

What if the seller clears a field? The count needs a number. For an optional field, `RecordForm` turns a blank control into a nil pointer. The [shelf exercise](/guides/migrations#clear) tests the difference between clearing a control and leaving it out of the request.

For a partial edit, [Selection.Apply](https://pkg.go.dev/github.com/mbriggs/grail/params#Selection.Apply) keeps the old value of any omitted field. By default, a blank number, date or boolean clears its pointer. A blank string supplies a pointer to `""`. A [JSON update](/guides/partial-updates) can send `null` to clear a pointer explicitly.

How do you tell an unchecked box from a setting the seller never saw? Put a hidden input with value `0` before the checkbox. Give both the same name and set the checkbox value to `1`. Call [WithCheckboxes](https://pkg.go.dev/github.com/mbriggs/grail/params#Selection.WithCheckboxes) on the selection. Grail reads `0` as off and the pair `0`, `1` as on. A blank value is invalid. Leave both controls out to keep the setting unchanged.

`f.Rows()` puts each error beside its control. For a rule that applies to the whole product, use `errs.AddBase(code, message)`. It appears in the summary above the fields.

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

Find the line that checks for **Parcel saved.**, just above the request for
the edit page. Add these two below it.

```go
webtest.AssertText(t, client.Get(path, 200), "2024-03-01T03:40:30.123456Z")
values.Set("parcel[scanned_at]", "2024-03-01T03:40:30.123456")
```

The generated test compares `values` with the edit page next, so it now
expects the reading in UTC.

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

## Edit many rows in one table {#table}

Someone walks the shelves and counts every product. They type the counts into one table and save it once. If somebody sells a mug meanwhile, what happens to the mug's row?

Follow Stockroom's [stock count](https://github.com/mbriggs/grail/blob/main/examples/store/web/controllers/stock_count_controller.go). Each row is a struct that the page owns.

1. Give `ChildRecordForm` that struct twice, as in `ChildRecordForm[stockRow, stockRow]`. It needs an integer `ID`. Only fields with a `form` tag can be sent, so the product's name is safe to show. Set `EditOnly` so that a row without an ID gets a 400 and can't add a product.
2. Load the rows and call `Parse`. Pass it a `*model.Errors`, or a mistake in any row comes back as an error with status 422 and no page. When saving, do both inside the transaction, with `ForUpdate`, so the stock can't change between the check and the save.
3. In the [template](https://github.com/mbriggs/grail/blob/main/examples/store/web/views/stock_count/edit.html.grail), write each row with `FieldsFor(row)`. That adds a hidden ID beside the first control, which says which product the row is. The block can go around the whole `<tr>`.
4. Put a message on the row it's about with `row.Form.AddErrors`. If any row has one, save nothing and show the page again with status 422. Every row keeps what was typed.

The page sends back the stock it showed beside each count. A row where the two match wasn't touched, so the sale stands. If someone did type a count, the row asks them to check it against the new stock.

If a product was deleted, `Parse` returns `params.ErrRowConflict` along with the remaining rows. Show them again so nobody has to retype the counts. Most other errors mean the form was tampered with, and come with no rows.

A check box needs the hidden `0` that `f.CheckBox` writes. Without it, unticking the box sends nothing, which leaves the row as it was.

## Translate one error {#translate}

A seller asks for French instructions. Start with the negative count. Leave the rule in the domain and translate its code where the controller prepares the response.

In `web/controllers/products/products_controller.go`, add this import.

```go
"github.com/mbriggs/grail/model"
```

Find `if !f.OK() {` in `ProductsController.save`. Both Create and Update call this method. Insert the following as the first statement inside that block. Calling [Localize](https://pkg.go.dev/github.com/mbriggs/grail/web#Form.Localize) after validation lets the form rebuild its messages from the issues it just collected.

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

Generate an Item with `category:references` and its form lists the categories by name. The scaffold uses the category’s required `name` column, or `title` if it has no name. The Show page prints the same name. With neither column, or with a password or token in the table, you get a box for the ID instead. That keeps a new form from listing everyone’s account.

The list comes from `editor` in the controller. It runs one query each time the form is shown, including after a mistake. Edit it to change the order or the label, or to leave out categories this visitor shouldn’t see. A private list also needs a check in the input’s `Save`, because someone can submit an ID the page never offered. The generated save checks only that the category exists.

The editor also receives the saved Item, which is zero for a new record. The [inventory example](https://github.com/mbriggs/grail/blob/main/cmd/grail/evolution_test.go) puts its name in the heading. A rejected rename then shows the old name above and the new one in the box.

Try an invalid count after another user adds a category. The rejected page should offer the new category and keep your selection. A value that has disappeared stays visible as the submitted ID. For a large catalog, replace the list with a [search page](/guides/queries#search-box).

## Add a choice that isn’t a column {#command}

A seller ticks **Notify subscribers** for one save. The choice belongs to that request, so the product has no column for it. Before you start, [add version checks](/guides/transactions#add-version) to the product form and [install the job tables](/guides/restocks#install).

Add an untagged `Notify bool` to `Input`. `web.RecordForm` binds the tagged fields and ignores this one. In the controller, import `net/http` and rename the generated `productFields` variable to `productColumns`. Then add a function that puts the checkbox after the columns.

```go
func productFields(target web.FormTarget, row domain.Product, r *http.Request) (web.Form[domain.Product], product.Input) {
	f, in := productColumns(target, row, r)
	if target.ID != 0 {
		in.Notify = f.Checkbox("notify", "Notify subscribers", false)
	}
	return f, in
}
```

`f.Rows()` writes the new field, and the page keeps the choice after a rejected count or a stale version. The last argument is the state on a fresh page. Only the edit form offers the choice, so `target.ID != 0` leaves it off New and ignores it on Create. A submission without the field means no. A malformed value returns 422 with a message beside the box.

In `save`, pick the method before calling it.

```go
save := in.Save
if in.Notify {
	save = in.SaveAndNotify
}
row, err := save(ctx, c.DB, id, version)
```

Save `SaveAndNotify` in `domain/product/notify.go`, with the queue it writes to. Both writes use `tx`, so neither survives without the other.

```go
package product

import (
	"context"

	"example.com/shop/domain"
	"github.com/mbriggs/grail/job"
	"github.com/mbriggs/grail/record"
)

type Notice struct {
	ProductID int64
	Name      string
}

const Notices job.Queue[Notice] = "stock.notice"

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

The notices wait in the queue until you [give the worker a handler](/guides/restocks#worker) for them.

Saving with nothing changed still succeeds, so it still sends a notice. Compare the version before and after if you want to skip that case.

In a request test, tick `product[notify]` and submit a count of `twelve`. [AssertChecked](https://pkg.go.dev/github.com/mbriggs/grail/web/webtest#AssertChecked) confirms the rejected page kept the choice. [AssertControlValue](https://pkg.go.dev/github.com/mbriggs/grail/web/webtest#AssertControlValue) reads the hidden version and the unsaved values on a conflict page.

## Keep an existing file {#optional-file}

For a combined name and photo edit, include a `*multipart.FileHeader` in the input. Submit a multipart form and use [Selection.ApplyMultipart](https://pkg.go.dev/github.com/mbriggs/grail/params#Selection.ApplyMultipart). Leaving the chooser empty preserves the old value. Start with a nil file pointer, update the name and replace the stored photo only when a new file arrives. Read it before the request ends. Use an explicit remove action for deletion.

The [portrait form](/guides/portrait) has a different contract. Uploading a new image is the only reason to submit it, so it requires one file.
