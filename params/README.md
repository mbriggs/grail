# Permitted input

Pick the fields for one operation. Load and authorize the record first.
Use [web.Bind](../web/README.md#scalar-form-fields) for a complete HTML
form, or a selection's Apply methods for a partial edit.

## Request structs

When one operation owns its input, mark the fields the client can set.
For example, a shop can let a seller edit a listing and upload a photo.

```go
type listingEdit struct {
    Name     string                `form:"name"`
    Quantity int64                 `form:"quantity"`
    Photo    *multipart.FileHeader `form:"photo"`
    OwnerID  int64
}

var listingFields = params.Tagged[listingEdit]("item").Must()
```

After body parsing, call `edit, err := web.Permitted(r, listingFields)`
for a new value or `edit, err := web.FormEdit(r, listingFields)(old)`
to preserve omitted fields. The keys are `item[name]`, `item[quantity]`
and `item[photo]`. Check file size before opening an upload. An empty
file chooser leaves the previous value alone.

Only explicit tags on directly declared exported fields grant access.
Tags on embedded members, database tags, untagged fields and `form:"-"`
grant none. Use a letter or underscore first, then letters, digits,
underscores or hyphens. Names use ASCII. A tag takes no options.
For `web.Bind`, use the same selection and typed field names such as
`model.Field[listingEdit, int64]("quantity")`. The template still controls
the labels and markup.

For an edit page, bind the submitted text before converting the whole
request. This keeps a malformed quantity such as `42x` visible. Here
`old` is the authorized listing and `id` is its route ID.

```go
f := web.Bind(listingFields, "/items", id, r.PostForm)
web.Text(&f, model.Field[listingEdit, string]("name"), "Name", old.Name)
web.Integer(&f, model.Field[listingEdit, int64]("quantity"), "Quantity", old.Quantity)
f.CheckMultipart(r.MultipartForm)
if !f.Valid(model.Errors[listingEdit]{}) {
    w.WriteHeader(http.StatusUnprocessableEntity)
    return page.Execute(w, f)
}
next, err := web.FormEdit(r, listingFields)(old)
```

Pass an empty `model.Errors[listingEdit]{}` when there are no domain
errors. Check `err` before using `next` since the file can still be invalid.
With the form as the data for a Go HTML template, render the text fields
inside the existing multipart form alongside its CSRF token and file input.

```html
{{range .Fields}}
  <label>{{.Label}} <input name="{{.Name}}" value="{{.Value}}"></label>
  {{if .Error}}<span>{{.Error}}</span>{{end}}
{{end}}
```

Use `Permit` when several operations select different fields on a shared
type. For example, a verified registration gets its email address from
the verification token and permits only the remaining fields.

## Partial edits

Save this as `input/listing.go` or use generated columns such as
`domain.Products.Name` in place of the typed fields.

```go
package input

import (
    "github.com/mbriggs/grail/model"
    "github.com/mbriggs/grail/params"
)

type Listing struct {
    Name string    `db:"name"`
    Quantity *int64 `db:"quantity"`
    Featured bool  `db:"featured"`
    OwnerID int64   `db:"owner_id"`
}

var Edit = params.Permit(
    model.Field[Listing, string]("name"),
    model.Field[Listing, int64]("quantity"),
    model.Field[Listing, bool]("featured"),
).Must()
```

`Must` panics during package initialization for duplicate, unknown or
mistyped fields. For a dynamically configured selection, check `Err()`
during setup and return that error to the operator. Apply `WithRoot("item")`
before either check to override the default form prefix. Anonymous and
generic types need an explicit prefix.

- For URL-encoded forms, call `next, err := input.Edit.Apply(old, r.PostForm)`
  after parsing. Use body values so the query string cannot override the edit.
- For multipart forms, call `input.Edit.ApplyMultipart(old, r.MultipartForm)`.
  A file under a scalar key rejects the edit even if a text value is present.
  Both form encodings reject nested keys such as `listing[name][]` and Rails
  component keys such as `listing[quantity(1i)]` for selected fields. This
  keeps a malformed field from silently dropping out of a partial edit.
- For a bounded JSON body, decode into `map[string]json.RawMessage` with
  `jsonv2.Unmarshal` from `encoding/json/v2` and `json.RawMessage` from
  `encoding/json`. Reject a decoding error or nil map with 400 before
  calling `input.Edit.ApplyJSON(old, object)`. This checks duplicate names,
  UTF-8 and trailing input. JSON uses bare field names.

| Submission | Effect |
| --- | --- |
| `listing[name]=Tea` | Keep the previous quantity and featured flag |
| `listing[featured]=0&listing[featured]=1` | Check the box |
| `{"quantity":null}` | Clear the nullable quantity |
| `listing[quantity]=` | Reject the empty integer |
| `{"owner_id":1}` | Ignore the unpermitted key and reject the empty edit |

Supported types are string, bool, int16, int32, int64, a calendar date
(`time.Time` in YYYY-MM-DD form) and pointers to those types. Only a
boolean accepts the ordered hidden and checked pair.

Use `Edit.WithCheckboxes()` when all boolean inputs in a partial form
use a hidden `0` followed by a checkbox marked `1`. A submitted field
must contain `0` alone or `0` followed by `1`. Omitting the field keeps
the previous value. This leaves JSON and the original selection unchanged.
See [Campfire account settings](../examples/once/web/account.go).

On any failure
the original value is returned intact. Validate and check the edit
version before saving. See [validation responses](../model/README.md#shared-responses).

## File fields

Keep the upload in the HTTP handler by embedding the domain input by value.
Select each field explicitly, including fields promoted from the embedded
struct. Paths through pointers or unexported structs are rejected.

```go
type listing struct {
    input.Listing
    Photo *multipart.FileHeader `db:"photo"`
}

var fields = params.Permit(
    model.Field[listing, string]("name"),
    model.Field[listing, *multipart.FileHeader]("photo"),
).Must()
```

After parsing the body, call `edit, err := web.Permitted(r, fields)`.
A file alone satisfies the requirement for at least one permitted field.
An unselected control leaves the existing photo alone and doesn't count
as a submitted field. A selected zero-byte file still counts. Repeated
parts, mixed text and file parts, nonempty text and JSON substitutes
reject the whole edit.

Check ownership and `edit.Photo.Size` before calling `web.ReadUpload(edit.Photo)`
or opening the file. A request owns the temporary file. Never store its
header for a worker. Treat the filename and media type as untrusted.
