# Generate domain records

For a [scaffolded app](../README.md#scaffold-a-web-app), run
`bin/grail db:generate` after migrating. Review the diff, run
`bin/grail db:generate --check` and test the application. The check
compares generated Go source. Changes to defaults, indexes and keys can
change that source. Schema differences that emit identical Go pass.
For custom tooling see [schema inspection](../schema/README.md).

## Choose the domain packages

Without configuration the CLI generates `domain/records.gen.go`. Stockroom sets [grail.json](../examples/store/grail.json) to place records alongside its inventory behavior. The scaffold reads the same configuration. Files in `web/` own HTTP handlers, templates and routes.

For a split application, put a file named `grail.json` at the application root before scaffolding.

```json
{
  "records": [
    {"package": "inventory", "output": "inventory/records.gen.go", "tables": ["products", "subscribers"]},
    {"package": "identity", "output": "identity/records.gen.go", "tables": ["people"]}
  ]
}
```

List each public table or view in exactly one package. One package may omit `tables` to receive everything unassigned. Explicit lists may include tables awaiting migration. Each output needs its own directory and a local path ending in `.gen.go`. The CLI renders and checks all destinations before replacing files. Each file is replaced atomically.

Within a package, foreign keys generate typed direct associations and inverse loading. Across packages, the database still enforces the foreign key and Grail generates the ID column. A caller importing both packages can use `identity.People.Find(ctx, tx, product.PersonID)` for a non-null key. Pass the same transaction to both operations. Keep tables together when bidirectional traversal matters. For an uncountable table such as `fish`, the type is `Fish` and the relation is `FishTable`.

For a list spanning domains, [batch the lookup](../docs/record.md#connected-package-comparison)
or use a [typed join](../docs/record.md#collated-keys-across-packages).
For a recurring dashboard, define a SQL view in a migration and list it
under the package that consumes the result in `grail.json`. Include tenant
keys in joins and restrict the rows each caller can see. See
[package ownership](../DECISIONS.md#d100-where-do-generated-associations-stop).

Add behavior in ordinary files in the same package as the generated types. See [Product.InStock](../examples/store/inventory/product.go). For objects without a table, define fields directly.

```go
type Metadata struct { Title string }

const title = model.Field[Metadata, string]("title")

func (m Metadata) Validate() model.Errors[Metadata] {
    var errs model.Errors[Metadata]
    errs.Require(title, m.Title, "Enter a title.")
    return errs
}
```

The same field works with `web.Text`. Validation only needs `github.com/mbriggs/grail/model`. [Pending and saved changes](../ACTIVE_RECORD.md#pending-and-saved-changes) use explicit column assignments and generated row comparisons.

Use `if err := m.Validate().Err(); err != nil { return err }` at a save boundary. The zero value of `model.Errors[T]` is ready for use. Its `Err()` returns nil on success. Returning the collection directly as an `error` would always produce a non-nil interface. Use `errors.As` with a `model.Errors[T]` target to recover validation failures.

`AddCode(field, code, message)` records a field error and `AddBase(code, message)` records one for the whole object. `Require` uses the code `blank` and `Add` uses `invalid`. Supply displayable messages without sensitive input. `Form.Valid` keeps parsing errors ahead of validation on the same field. The shared fields template renders other field errors inline and puts base and unbound errors in `Form.Summary`.

### Read across domains with a view

Suppose fulfillment owns orders and order lines. Accounts owns customers,
and catalog owns products. Put this view in a migration and assign
`order_summaries` to fulfillment. Joining on both parts of each key
keeps tenants separate. Filtering inside the left join preserves lines
for unlisted items while hiding their titles.

```sql
CREATE VIEW order_summaries AS
SELECT l.tenant_id, l.order_id, l.line_no, c.name AS buyer, p.title
FROM order_lines l
JOIN orders o ON o.tenant_id=l.tenant_id AND o.id=l.order_id
JOIN customers c ON c.tenant_id=o.tenant_id AND c.id=o.customer_id
LEFT JOIN products p ON p.tenant_id=l.tenant_id AND p.sku=l.sku AND p.listed=1;
```

After migrating and generating, pass the authorized tenant to the query.
Order by the complete line key within that tenant for repeatable pages
over a stable snapshot.

```go
s := fulfillment.OrderSummaries
lines, err := s.Where(s.TenantID.Eq(tenantID)).
    Order(s.OrderID.Asc(), s.LineNo.Asc()).Limit(50).All(ctx, db)
```

Check pointer fields for nil, including `Title`. Grail infers no primary
key for this view. Use explicit predicates for a single line and write
through the owning table. Generated view relations reject bulk writes,
even on updatable PostgreSQL views. Use database privileges to restrict
raw SQL. PostgreSQL materialized views need an explicit refresh. Consider
how long stale visibility rules can safely persist before choosing one.

Review the view definition in `db/schema.sql` as well as running
`db:generate --check`. A changed visibility predicate can leave every
generated field unchanged.

### Permitted input

Declare the editable fields in the controller using `github.com/mbriggs/grail/params`.
After parsing the request, pass the body values and a starting record.

```go
var productParams = params.Permit(inventory.Products.Name, inventory.Products.InventoryCount).Must()

// Inside a create handler
product, err := productParams.Apply(inventory.Products.New(), r.PostForm)
```

For an edit, pass the loaded product instead of the draft. Check `err`
before saving. Unknown keys are ignored. Missing fields retain their values.
Repeated scalars, malformed values and submissions without a permitted
field return the original record and `model.Errors`. Keep authorization,
version checks and domain validation in the operation.

The default keys are `product[name]` and `product[inventory_count]`.
Use `WithRoot("restock")` to change the prefix. `ApplyJSON` takes an
already decoded object with unprefixed keys. The [scalar decoder](../params/README.md)
supports strings, booleans, int16, int32, int64, calendar dates (`time.Time`) and nullable pointers to them.

## PostgreSQL field types

- Go fields use pgx-compatible db tags. An enum such as `state AS ENUM ('in progress', 'live')` produces a named string type State and constants StateInProgress and StateLive. Domains use their base Go types. Numeric and range types use pgtype. Arrays use Go slices, which assume one dimension, standard bounds and non-null elements. A nullable column adds a pointer except for [scalar multiranges](../DECISIONS.md#d14-nullable-postgresql-multiranges-use-nil-slices), where a nil slice represents SQL NULL.
- When the schema uses custom PostgreSQL types, `macaddr8[]`, or arrays of multiranges such as `nummultirange[]`, the generated file includes `domain.RegisterTypes`. Call it on each new connection before reading records. For a pgx pool, assign `config.AfterConnect = domain.RegisterTypes` before opening the pool. This resolves database-specific IDs by name, including enum arrays. The generated package requires pgx v5 with LoadTypes support.
- Regenerate models that use PostgreSQL `citext`, `hstore` or `ltree`, including domains and arrays. Inspection records the owning extension in `Column.TypeExtension` for both columns and function arguments. Refresh saved catalog metadata before generating from it. A same-named application type does not inherit an extension codec. `RegisterTypes` resolves all three base types in their inspected schemas with one catalog query per connection. It runs a second query only when derived types need registration. Include the extension schema in the application’s `search_path` for its operators. Case-insensitive `citext` strings retain their original spelling.
- PostgreSQL `interval` uses `pgtype.Interval`. Keep calendar months, days and elapsed microseconds separate. For example, `pgtype.Interval{Months: 1, Valid: true}` can advance a date differently from 30 days. Inspection uses transaction-local PostgreSQL interval formatting. Refresh older catalog exports made under a different `IntervalStyle` before regenerating defaults.
- PostgreSQL `time without time zone` uses `pgtype.Time`. Microseconds count from midnight through `24:00:00` inclusive. Generated drafts apply the precision of literal casts and then the column precision. PostgreSQL rounds values on write, so read the returned row for the stored time. Rails truncates Ruby time assignments before writing.
- PostgreSQL `bit` and `bit varying` use `pgtype.Bits`. The most significant bit comes first. For example, `pgtype.Bits{Bytes: []byte{0x30}, Len: 4, Valid: true}` represents `0011`. Check text input for characters outside `0` and `1` before calling `Bits.Scan`. Generated drafts include literal defaults that already fit the declared width. PostgreSQL evaluates expressions and casts that pad or truncate a value.
- PostgreSQL `inet` and `cidr` use `netip.Prefix`. Use `netip.ParsePrefix` for input with a mask. For a host address use `netip.PrefixFrom(addr, addr.BitLen())`. An `inet` prefix preserves host bits. A `cidr` network requires those bits to be zero. PostgreSQL `macaddr` and `macaddr8` use `net.HardwareAddr`. Use `net.ParseMAC` and check for six or eight bytes respectively. See the [generated workstation example](../recordgen/testdata/native_upsert_test.go).
- PostgreSQL `ltree` paths use Go strings and support native ordering. To compose a hierarchy query, declare a [function returning table rows](../AREL.md) with a predicate such as `path <@ root`. The [generated topics example](../recordgen/testdata/native_upsert_test.go) calls `Subtree("Top.Red").Order(Topics.ID.Asc()).All(ctx, db)`. This includes `Top.Red.Berry` and excludes `Top.Reddish`.
- A PostgreSQL `hstore` maps to `pgtype.Hstore` (`map[string]*string`). Use `value, present := profile.Settings["language"]` to distinguish a missing key from a present key with a NULL value. On a nullable column, a nil field pointer means SQL NULL. An empty map stores an empty document. [Generated models](../recordgen/testdata/native_upsert_test.go) track edits to both map entries and the strings they point to.
