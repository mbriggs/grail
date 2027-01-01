# Accept a partial JSON stock update

A handheld scanner reports the number of mugs on a shelf. The scanner selects a product in the URL. Once the shop checks that the seller can edit that product, the request body can change only its count. An ID in the body cannot redirect the edit to another product.

## Choose the input {#shape}

Use a flat object with one permitted field, `inventory_count`. The URL supplies the product ID. Look up the product within the seller's authorized catalog. For a browser using session cookies, keep the same request forgery protection as on the [edit form](/guides/product-forms).

Suppose the shop has five mugs. A scanner that reports zero has counted an empty shelf. A scanner that omits the count has told you nothing about the shelf. Decoding both messages straight into a new Go struct would leave the same zero value in the count field.

| Scanner sends | Result |
| --- | --- |
| `{"inventory_count":0}` | Set the count to zero. |
| `{"inventory_count":0,"id":42}` | Set the count to zero and keep the original product ID. |
| `{"name":"Plate"}` or `{}` | Reject the edit because it contains no permitted field. |
| `{"inventory_count":null}` or `{"inventory_count":2.5}` | Reject the edit because the count requires a whole number. |
| `{"inventory_count":1,"inventory_count":2}` | Reject the object before applying either value. |

## Apply the change in memory {#apply}

Create `domain/count_test.go` in the [shop](/guides/shop). This test needs only the generated types. It runs on either engine.

```go
package domain

import (
	"testing"

	"github.com/mbriggs/grail/params"
)

var countFields = params.Permit(Products.InventoryCount).Must()

func TestCountUpdate(t *testing.T) {
	old := Product{ID: 7, Name: "Mug", InventoryCount: 5}
	object, ok := params.JSONObject([]byte(`{"inventory_count":0,"name":"Plate","id":42}`))
	if !ok {
		t.Fatal("expected an object")
	}
	next, err := countFields.ApplyJSON(old, object)
	if err != nil || next.InventoryCount != 0 || next.ID != 7 || next.Name != "Mug" {
		t.Fatal(next, err)
	}
	for _, body := range []string{`{}`, `{"name":"Plate"}`, `{"inventory_count":null}`, `{"inventory_count":2.5}`} {
		object, ok := params.JSONObject([]byte(body))
		if !ok {
			t.Fatal(body)
		}
		row, err := countFields.ApplyJSON(old, object)
		if err == nil || row.InventoryCount != 5 {
			t.Fatalf("accepted %s or changed the count", body)
		}
	}
	for _, body := range []string{`[]`, `null`, `{"inventory_count":1,"inventory_count":2}`} {
		if _, ok := params.JSONObject([]byte(body)); ok {
			t.Fatalf("accepted %s", body)
		}
	}
}
```

```bash
go test -count=1 -v ./domain -run '^TestCountUpdate$'
```

The test separates three decisions. `Must` checks the field list when the package initializes. `JSONObject` checks the message shape and rejects duplicate keys. `ApplyJSON` applies permitted fields to a copy of the product. If conversion fails, it returns the original product with field errors.

Try changing the first count from `0` to `-1`. The value fits the integer field, so the first assertion now sees a count of −1. Restore zero. The shop still needs a rule to keep stock from going negative.

## Decide what to save {#write}

At the HTTP boundary, limit the body with [http.MaxBytesReader](https://pkg.go.dev/net/http#MaxBytesReader) before reading it. Return 413 if the request exceeds the limit. Decode with `params.JSONObject` before calling the domain operation so a duplicate field cannot silently replace an earlier value.

In the domain operation, load the current row inside the [write transaction](/guides/transactions). On PostgreSQL, lock the row before applying the edit. The SQLite shop already uses immediate transactions. Run the [stock validation rule](/guides/product-forms#owner) on the proposed count. A negative integer can pass type conversion and still fail that rule.

Return 400 for malformed input and 422 for a field the seller can correct. Return the saved count only after commit. If a delayed scanner reading could overwrite a more recent sale, require a revision with the request and reject stale readings before saving.
