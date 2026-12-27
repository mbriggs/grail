# Validation errors

Accumulate issues on typed fields. A generated column also works wherever
a field of the same model and value type is expected.

```go
type Product struct { Name string }
var name = model.Field[Product, string]("name")

func validate(p Product) error {
    var issues model.Errors[Product]
    issues.Require(name, p.Name, "Enter a product name.")
    return issues.Err()
}
```

Use `Err()` when returning an error. An empty value assigned directly to
an `error` interface is non-nil. Copies can grow independently. Use
`issues.Has(name)` to detect an issue even if its message is empty, or
`issues.HasCode(name, "blank")` to check a particular reason. Use
`issues.AddBase("closed", "Shop closed.")` for an object-level issue
and `issues.HasCode(nil, "closed")` to query it.

## Common rules

```go
errs.Require(Artists.Name, name, "Enter a name.")
errs.MaxLength(Artists.Name, name, 150, "Use at most 150 characters.")
errs.Between(Artists.Position, position, 1, 100, "Choose 1 to 100.")
if color != "" {
    errs.OneOf(Artists.Color, color, colors, "Choose a color from the list.")
}
```

| Rule | Refuses | Code |
| --- | --- | --- |
| `Require` | Text that is empty or only spaces | `blank` |
| `RequireValue` | A nil pointer, such as a choice that nobody made. Zero is a value | `blank` |
| `MaxLength`, `MinLength` | Too many or too few characters | `too_long`, `too_short` |
| `Match` | Text that a compiled `regexp` doesn't match | `invalid` |
| `OneOf` | A value that isn't in the list | `not_allowed` |
| `Between` | A number, or other ordered value, outside the range | `out_of_range` |
| `Check` | Whatever you decide, such as a name that is taken | your own |

Every rule but `Require` and `RequireValue` adds nothing to a field that already has an issue, so the first
one is what a person reads. A blank name is then only blank, and not also too short. Call
`Require` first, since it always adds its own.

Use `Require` for text. An empty field is sent as empty text, which `RequireValue` accepts.

`Check` is for a condition of your own, and `AddCode` for an issue to add whatever else
the field has:

```go
errs.Check(Artists.Name, !taken, "taken", "This name is taken.")
```

Text rules take a text column of the model, nullable or not. `OneOf` and `Between` take
any of its columns, since the value can have a type of its own, such as `Color`. The
compiler doesn't check there that the value belongs to the column.

Empty text gets no special treatment, so it isn't one of the allowed values unless the
list has it. Put the rules of an optional field in an `if`, as above. Validate the text
that you save. If you trim it, trim it first.

Characters are Unicode code points, as in PostgreSQL's `varchar(n)`. An accent typed as
its own character counts, and so does each part of a joined emoji. For a limit in bytes,
such as a password's 72, compare `len` yourself. Start a pattern with `\A` and end it
with `\z`, or it also accepts longer text around a match. No rule checks that text is
valid UTF-8.

## Empty values

A nullable column is a pointer. `model.Value(p)` reads one, with the zero value for nil.
`model.Optional(text)` is nil for `""`, so it saves as NULL. Neither trims, and neither
can tell a missing text from an empty one.

```go
if email := model.Value(artist.Email); email != "" {
    errs.Match(Artists.Email, email, address, "Enter an email address.")
}
artist.Hometown = model.Optional(strings.TrimSpace(in.Hometown))
```

Don't use `Value` where a missing value means something else than an empty one, such as
a field that a PATCH request left out. With `web.RecordForm`, a `*string` field is
already nil when its control is empty.

## Check parent IDs

For parent IDs, bind each existence check to the scope this user can
reference. Run the checks in the same transaction as the write. PostgreSQL
can lock matching keys until commit. SQLite uses the write transaction
without `ForKeyShare()`. Keep the database foreign keys as well.

```go
refs := model.References[Review, record.DB]{
    {Field: Reviews.ProductID, Message: "Choose an available product.",
        Exists: availableProducts.Where(Products.ID.Eq(in.ProductID)).ForKeyShare().Exists},
}
if err := refs.Validate(ctx, tx); err != nil {
    return Review{}, err
}
```

Range over `issues.All()` to get every field, code and message in validation
order. JSON encoding groups messages by field. For example, the two errors
above together produce

```json
{"base":["Shop closed."],"name":["Enter a product name."]}
```

Repeated messages stay in order within each array. An empty result
encodes as `{}`. A field literally named `base` shares its array with
object errors. Use `All` to build a different representation when the
distinction or machine codes matter. Only put public text in messages
returned to clients. [Stockroom](../examples/store/web/controllers/product_updates_controller.go) checks
for a single failure before exposing validation errors from a transaction.

## Exact text values

`model.Decimal(text)` returns the normalized value and a success flag.
Write up to 1000 characters, with an optional leading minus, one or more
digits and an optional decimal point followed by digits. It removes
redundant zeroes and rejects exponents and non-finite values. For example,
`-0.000` becomes `0` and `0010.2300` becomes `10.23`.

`model.UUID(text)` checks the hexadecimal groups of 8, 4, 4, 4 and 12
digits separated by hyphens. It returns lowercase text and a success flag.
Both functions check the representation only. Enforce domain rules such
as a maximum price or a specific UUID version in the caller.

## Combine nested errors

When a child form fails, import its issues at the path the client
uses to find that child. For example, `issues.Import("packs[1]", pack.Form.Issues...)`
copies a label error to `packs[1].label` and an object error to
`packs[1].base`. The original issues and their codes are preserved.
Use an empty path to copy root issues. Build paths from known associations
and validated positions. See the [inventory example](../examples/sqlite/README.md#locate-a-rejected-child).

## Shared responses

Use `model.Issues` to handle validation errors from any model. This
example returns ordered issues with codes in JSON, or an escaped HTML
summary. Use `web.Send` for the response and pass any remaining error to
`web.Failure`. A rollback failure must reach the error reporter.
`model.Issues` also declines joined failures with multiple causes.

```go
package input

import (
    "encoding/json"
    "fmt"
    "html"
    "net/http"
    "slices"

    "github.com/mbriggs/grail/model"
    "github.com/mbriggs/grail/web"
)

func Invalid(r *http.Request, err error) (web.Response, error) {
    issues, ok := model.Issues(err)
    if !ok {
        return nil, err
    }
    return func(w http.ResponseWriter) error {
        w.Header().Add("Vary", "Accept")
        switch (&web.Controller{Request: r}).Negotiate(web.HTML, web.JSON) {
        case web.JSON:
            w.Header().Set("Content-Type", web.JSON)
            w.WriteHeader(422)
            return json.NewEncoder(w).Encode(slices.Collect(issues))
        case web.HTML:
            w.Header().Set("Content-Type", "text/html; charset=utf-8")
            w.WriteHeader(422)
            for issue := range issues {
                if _, err := fmt.Fprintf(w, "<p>%s</p>", html.EscapeString(issue.String())); err != nil {
                    return err
                }
            }
        default:
            w.WriteHeader(406)
        }
        return nil
    }, nil
}
```

Use this only for public validation messages. Call it after handling
configuration errors at startup. In the ordered JSON response, an empty
`Field` denotes an object error. Clients can translate `Code` independently
of the default `Message`.
