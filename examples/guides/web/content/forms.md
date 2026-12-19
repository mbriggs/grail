# Reject invalid stock counts

Show a validation error next to the field, keep the seller’s other changes and confirm that the database still holds the last good count.

## Choose who owns the rule {#owner}

A stock count of zero means the shelf is empty. In this shop a negative count means someone made a mistake. A store that tracks backorders might choose a different rule.

Open `domain/product.go` in the [tutorial shop](/guides/getting-started). Replace the existing Validate method with this one. The scaffold already imports the model package.

```go
func (in ProductInput) Validate() model.Errors[Product] {
	var errs model.Errors[Product]
	errs.Require(Products.Name, in.Name, "Name is required.")
	if in.InventoryCount < 0 {
		errs.AddCode(Products.InventoryCount, "negative", "Enter zero or more.")
	}
	return errs
}
```

The generated column identifies the field. The code `negative` can stay the same if you change the wording. Return the whole collection here so the form can show both problems at once. When returning a Go error from a write, use `errs.Err()` so an empty collection becomes nil.

## Try a rejected edit {#edit}

Restart `bin/grail server` after changing Go code. Open a saved product, choose **Edit Product** and enter a new name and a count of **-1**. Save. The form should retain both edits and show **Enter zero or more.** beside the count. The response has status 422. Return to the product list and open the original name. Its stored count has not changed.

The controller checks the input to redisplay the submitted form. The save method checks the rule again because a command or worker can call it without a form. Keep validation free of writes and network calls. If other applications can modify this table directly, add a database constraint too.

## Follow a field through the form {#binding}

Look for `productFields` in `web/controllers/products_controller.go`. It lists the columns the browser may change. The root `product` gives the count its HTML name, `product[inventory_count]`. The controller gets the row ID from the route. A submitted ID cannot select another product through this form.

The form method binds the request and converts the count with `web.Integer`. A string like `five` fails conversion before the save. The form keeps the exact text and shows a conversion error for that field. It can still show a missing name from your validator.

## Choose a different input shape {#input}

For a form that edits generated columns, keep the scaffold’s typed column list. For a request with its own Go struct, use [params.Tagged](https://pkg.go.dev/github.com/mbriggs/grail/params#Tagged) to select explicitly tagged fields and [web.TaggedForm](https://pkg.go.dev/github.com/mbriggs/grail/web#TaggedForm) for labelled controls. Leave server-owned values such as the current user untagged. Set those after authorizing the request.
