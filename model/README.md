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
returned to clients. [Stockroom](../examples/store/web/patch.go) checks
for a single failure before exposing validation errors from a transaction.
