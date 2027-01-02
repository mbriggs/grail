# Generate domain records

For a [scaffolded app](../README.md#scaffold-a-web-app), run
`bin/grail db:generate` after migrating. Review the diff, run
`bin/grail db:generate --check` and test the application. The check
compares generated Go source. Changes to defaults, indexes and keys can
change that source. Schema differences that emit identical Go pass.
For custom tooling see [schema inspection](../schema/README.md).

## Generate typed SQL queries

Put `queries.sql` beside the configured records output, then run
`bin/grail db:generate` against the migrated database. Grail prepares
each statement and emits functions in the same Go file as the records.
Commit the SQL and the generated file. Run `bin/grail db:generate --check`
in CI to prepare the SQL again and detect stale output, including queries
you removed. In development, `bin/grail server` regenerates queries when
the SQL or a bound Go struct's fields, types or `db` tags change. Editing
an unrelated method needs no database connection. Schema changes still
need migration and regeneration.

For example, [Campfire](../examples/campfire/chat/queries.sql) uses SQLite
to read a page for search indexing.

```sql
-- name: ReindexPage :many
-- params: after int64, size int
-- result: id int64, body string, filename string
SELECT m.id, m.body, coalesce(f.filename, '') AS filename
FROM messages m LEFT JOIN message_files f ON f.message_id = m.id
WHERE m.id > :after ORDER BY m.id LIMIT :size;
```

Call `page, err := ReindexPage(ctx, tx, after, 100)`. Each
`ReindexPageRow` has ID, Body and Filename fields. Generated queries accept a `record.DB` and scan by position. Use `pg.Wrap(pool)` or `sqlite.Wrap(pool)` at startup, then pass the handle or a managed `record.Tx` to each query. A mismatched database returns `record.ErrDialectMismatch` before executing SQL.

When a package has too many queries for one file, split them by topic into files such
as `artists.queries.sql` beside `artists.go`. They share the package's names and its
generated file, so moving a query changes no Go code. Two queries with one name fail,
and the error names both places. Other `.sql` files are left alone.

Start each statement with a separate `-- name:` line, a Go function
name and one of these modes. Lowercase names keep queries private. Put optional parameter and result lines
below it, before the SQL. A comment can sit between them. Give computed columns stable aliases and select
columns in the order you want them in the result.

| Mode | Return values |
| --- | --- |
| `:one` | First value and error. No match gives `sql.ErrNoRows`. |
| `:many` | Slice and error. No matches give an empty slice. |
| `:each` | Pass each row to a final `func(Row) error` argument. The first error stops iteration and closes the rows. |
| `:exec` | Error only. Use it for a function that returns nothing, such as `pg_advisory_xact_lock`. |
| `:execrows` | Affected row count as `int64` and error. |

Use a row mode for writes with `RETURNING`. One column produces a scalar.
Multiple columns produce a struct named after the function with a
`Row` suffix. Treat these as projections. To share a result type, put
`-- into: ProductSummary` where you would put `-- result:`. Grail checks
each column against a field of a local struct. Use an SQL alias or a
`db` tag for different names and `db:"-"` to ignore a field. All exported
fields must match. Keep the struct in an ordinary Go file in the package.

You can also use `-- into: Product` to load a complete generated record.
Select every database column exactly once. Grail takes the same revision
snapshot as a record read. SQL writes run directly, so use record methods
for lifecycle hooks.

### Bind a struct by name

When several arguments share a type, bind a local struct and keep trusted
values like the signed-in user's ID separate. For example, [Campfire's
settings update](../examples/campfire/accounts/queries.sql) takes
`-- params: edit Settings, user int64`. The Go call is
`updateSettings(ctx, db, edit, user)`. The SQL checks the user's role
and uses `coalesce` to leave omitted settings alone.

```go
type Settings struct {
    VoiceNotesEnabled *bool
    RestrictEmoji     *bool `db:"restrict_custom_emoji_to_administrators"`
}
```

Each exported field supplies one named parameter. Use
`:voice_notes_enabled` on SQLite or `@voice_notes_enabled` on PostgreSQL.
A `db` tag overrides the name. Use `db:"-"` to skip a field. Grail rejects
unused fields, duplicate bindings and positional parameters for structs.
The same rules work for a generated record with all its columns. The
generated function reads fields directly and passes nil pointers as NULL.

### Parameter and result types

- SQLite uses `:name` bindings. Declare each parameter once with a Go
  type. The declaration controls argument order. SQL can reuse bindings.
- PostgreSQL accepts `@name` or positional `$1`, `$2` bindings. Choose one
  style per query. Grail rewrites named parameters with pgx during
  generation. Declare parameters in Go argument order and repeat a name
  in SQL as needed. Grail infers types from PostgreSQL. See
  [Stockroom](../examples/store/inventory/queries.sql) for an example.
- A PostgreSQL `uuid` is a `pgtype.UUID` unless you declare a `string`, `*string` or
  `[]string`. `-- params: id string` with `WHERE id = @id` needs no cast, and an ID
  that isn't a UUID fails with SQLSTATE 22P02, as it does in a cast. For a list with NULL in
  it, leave the declaration out and use the `[]pgtype.UUID`.
- A nil list binds as an empty one, so `id <> ALL(@skip::bigint[])` skips nothing. To
  pass NULL for a missing list, declare a pointer such as `*[]int64`.
- For a list, declare `-- params: ids []int64`. Use
  `WHERE id = ANY(@ids::bigint[])` on PostgreSQL or
  `WHERE id IN (SELECT value FROM json_each(:ids))` on SQLite.
  SQLite binds supported scalar slices as one JSON argument. A
  `[]byte` parameter remains a blob.
- Result types default to pointers because a join can introduce NULL
  even for a required column. Use `-- result: id int64` to assert a
  non-null ID. Use `*int64` for a nullable integer. You can list only
  the fields that need declarations.
- Grail checks declared Go types against known database types. SQLite
  expressions such as `count(*)` often have no declared type. Give them
  an alias and an explicit type. These declarations and non-null
  assertions are checked when scanning actual rows. Test the NULL cases.

The Go compiler checks callers against generated signatures. The
generation step checks SQL against the database. It cannot establish
uniqueness, authorization or the values an expression will return.
Keep dynamic scopes in arel when the query changes with user input.

## Choose the domain packages

Without configuration the CLI generates `domain/records.gen.go`. Stockroom sets [grail.json](../examples/store/grail.json) to place records alongside its inventory behavior. The scaffold reads the same configuration. Files in `web/` own HTTP handlers, templates and routes.

One package suits a small application. Give each part of a larger one, such as billing, a package with its tables, queries and rules. [The modules guide](../examples/guides/web/content/modules.md) says when and how. `grail generate scaffold --in billing Invoice number:string` adds the package or the table to `grail.json`, and `generate model` takes `--in` too. You can also edit the file yourself:

```json
{
  "records": [
    {"package": "inventory", "output": "inventory/records.gen.go", "tables": ["products", "subscribers"]},
    {"package": "identity", "output": "identity/records.gen.go", "tables": ["people"]}
  ]
}
```

List each public table or view in one package or in the top-level
`sql_only` list. For example, `"sql_only": ["chat_directory"]` keeps the
view available to checked SQL and skips its Go record and relation.
The entry overrides a catch-all package. Naming a table in both lists
is an error. To scaffold that table, move it to a records package first.

One package may omit `tables` to receive everything unassigned. Explicit lists may include tables awaiting migration. Each output needs its own directory and a local path ending in `.gen.go`. The CLI renders and checks all destinations before replacing files. Each file is replaced atomically.

### Give a package queries of its own

Use `"tables": []` for a package that owns queries alone. For example,
[Campfire’s demo command](../examples/campfire/cmd/demo/queries.sql) seeds
data in tables owned by two other packages.

```json
{"package": "main", "output": "cmd/demo/queries.gen.go", "tables": []}
```

`db:generate` stops and prints the entry when a folder with such a file isn't listed.
This entry requires a sibling `queries.sql` or `NAME.queries.sql` and takes no associations.
The other packages still own every table. Omit `tables` only for the
package that should receive all unassigned tables.

### Choose the records API

When you compose collections of records, use typed scopes. When you need
one database operation with its own result shape, use
[checked SQL](#generate-typed-sql-queries). [Campfire](../examples/campfire/grail.json) uses both for accounts and chat.

```json
{
  "records": [
    {"package": "inventory", "output": "inventory/records.gen.go"}
  ]
}
```

Run `bin/grail db:generate` and compile callers. Generated models with a primary key embed
`record.Table[Product]` on both databases. Their typed methods enforce key
types and lock versions. Views expose only `record.Collection[Product]`.
Keyless tables add creation and bulk writes without key-based methods. Keep the generated package separate from the code you edit
most often so Go can reuse its archive.

Grail scaffolds each input model in its own package. For the configuration
above, `product.Input` goes in `inventory/product/input.go`.

```go
func lowStock(limit int32) record.Collection[Product] {
    return Products.Where(Products.InventoryCount.Lt(limit)).Order(Products.Name.Asc())
}

rows, err := lowStock(5).Limit(20).All(ctx, tx)
```

Collections support typed filters, joins, ordering, pagination, locking,
keyset batches, revision tracking, keyed writes, counters, timestamps,
`FindOrCreate`, `CreateOrFind` and the bulk insert and upsert methods.
For example,
`Products.UpdateCounters(ctx, tx, id, record.Add(Products.InventoryCount, -1))`
adjusts stock in one statement. Use `Touch` and `TouchWhere` for explicit
timestamp updates. The adapters scan in schema order. Use
`arel.Query(scope)` for the wider select builder, `arel.ColumnOf(Products.ID)`
for a bare column and `arel.NumberOf(Products.InventoryCount)` for arithmetic
and aggregates with the database's sum and average types.

Call finders directly on a filtered or paged collection.

```go
page := lowStock(5).Limit(20)
listed, err := page.Contains(ctx, tx, product)
```

Write reports and custom return shapes in `queries.sql`. PostgreSQL
functions returning a set of table rows keep their typed wrappers. For
example, `ItemsAbove(1).Where(Items.Label.Eq("second")).First(ctx, tx)`
returns an item with its original values tracked. Only tables with
these functions compile the full `record.Relation` for the wrapper.
Views and functions stay read-only.

PostgreSQL fields support array, JSONB, range, interval and full-text
operators. For example, use `Events.Where(Events.Labels.Contains("urgent"))`.

Set `"associations": true` on a records package to generate
association helpers. New applications set it for `domain`. Declaring a `through` path also enables them. Use
`Products.Preload(Products.Reviews)` for eager loading.
These options leave database foreign keys unchanged.

With associations enabled, foreign keys within a package generate typed direct associations
and inverse loading. Across packages, Grail generates the ID column. A caller
importing both packages can use `identity.People.Find(ctx, tx, product.PersonID)`
for a non-null key. Pass the same transaction to both operations. Keep
tables together when bidirectional traversal matters. For an uncountable table
such as `fish`, the type is `Fish` and the relation is `FishTable`.

An association takes its name from the table, or from the column if that says more, so
`invoices.approver_id` gives `Invoice.Approver` and `User.Invoices`. If two keys of a table go
to the same place, both names on that side say which key they follow, such as
`User.InvoicesByApprover` and `User.InvoicesByUser`. When you add the second key and generate
again, code that uses `User.Invoices` stops compiling. Choose the one it meant.

For a list spanning domains, [batch the lookup](https://github.com/mbriggs/grail/blob/1e16ea5d/docs/archive/record.md#connected-package-comparison)
or use a [typed join](https://github.com/mbriggs/grail/blob/1e16ea5d/docs/archive/record.md#collated-keys-across-packages).
For a recurring dashboard, define a SQL view in a migration and list it
under the package that consumes the result in `grail.json`. Include tenant
keys in joins and restrict the rows each caller can see. See
[package ownership](https://github.com/mbriggs/grail/blob/1e16ea5d/docs/archive/DECISIONS.md#d100-where-do-generated-associations-stop).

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

Validation only needs `github.com/mbriggs/grail/model`. [Pending and saved changes](https://github.com/mbriggs/grail/blob/1e16ea5d/docs/archive/ACTIVE_RECORD.md#pending-and-saved-changes) use explicit column assignments and generated row comparisons.

Use `if err := m.Validate().Err(); err != nil { return err }` at a save boundary. The zero value of `model.Errors[T]` is ready for use. Its `Err()` returns nil on success. Returning the collection directly as an `error` would always produce a non-nil interface. Use `errors.As` with a `model.Errors[T]` target to recover validation failures.

`AddCode(field, code, message)` records a field error and `AddBase(code, message)` records one for the whole object. `Require` uses the code `blank` and `Add` uses `invalid`. Supply displayable messages without sensitive input. `Form.AddErrors` keeps parsing errors ahead of validation on the same field. The shared fields template renders other field errors inline and puts base and unbound errors in `Form.Summary`.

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

For tables with a primary key, `Products.IsNew(row)` recognizes a draft
from `Products.New()`, even if you assigned the key. `Products.IsPersisted(row)`
recognizes a tracked row from a full read or a successful write. Neither
method queries the database or checks whether a later transaction deleted
the row. Both return false for struct literals and the copy from
`Products.Original(row)`. Keep the value returned by `Save`. Its input
keeps its previous state.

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

- Go fields use pgx-compatible db tags. An enum such as `state AS ENUM ('in progress', 'live')` produces a named string type State and constants StateInProgress and StateLive. Domains use their base Go types. Numeric and range types use pgtype. Arrays use Go slices, which assume one dimension, standard bounds and non-null elements. A nullable column adds a pointer except for [scalar multiranges](https://github.com/mbriggs/grail/blob/1e16ea5d/docs/archive/DECISIONS.md#d14-nullable-postgresql-multiranges-use-nil-slices), where a nil slice represents SQL NULL.
- When the schema uses custom PostgreSQL types, `macaddr8[]`, or arrays of multiranges such as `nummultirange[]`, the generated file includes `domain.RegisterTypes`. Call it on each new connection before reading records. For a pgx pool, assign `config.AfterConnect = domain.RegisterTypes` before opening the pool. This resolves database-specific IDs by name, including enum arrays. The generated package requires pgx v5 with LoadTypes support.
- Regenerate models that use PostgreSQL `citext`, `hstore` or `ltree`, including domains and arrays. Inspection records the owning extension in `Column.TypeExtension` for both columns and function arguments. Refresh saved catalog metadata before generating from it. A same-named application type does not inherit an extension codec. `RegisterTypes` resolves all three base types in their inspected schemas with one catalog query per connection. It runs a second query only when derived types need registration. Include the extension schema in the application’s `search_path` for its operators. Case-insensitive `citext` strings retain their original spelling.
- PostgreSQL `interval` uses `pgtype.Interval`. Keep calendar months, days and elapsed microseconds separate. For example, `pgtype.Interval{Months: 1, Valid: true}` can advance a date differently from 30 days. Inspection uses transaction-local PostgreSQL interval formatting. Refresh older catalog exports made under a different `IntervalStyle` before regenerating defaults.
- PostgreSQL `time without time zone` uses `pgtype.Time`. Microseconds count from midnight through `24:00:00` inclusive. Generated drafts apply the precision of literal casts and then the column precision. PostgreSQL rounds values on write, so read the returned row for the stored time. Rails truncates Ruby time assignments before writing.
- PostgreSQL `bit` and `bit varying` use `pgtype.Bits`. The most significant bit comes first. For example, `pgtype.Bits{Bytes: []byte{0x30}, Len: 4, Valid: true}` represents `0011`. Check text input for characters outside `0` and `1` before calling `Bits.Scan`. Generated drafts include literal defaults that already fit the declared width. PostgreSQL evaluates expressions and casts that pad or truncate a value.
- PostgreSQL `inet` and `cidr` use `netip.Prefix`. Use `netip.ParsePrefix` for input with a mask. For a host address use `netip.PrefixFrom(addr, addr.BitLen())`. An `inet` prefix preserves host bits. A `cidr` network requires those bits to be zero. PostgreSQL `macaddr` and `macaddr8` use `net.HardwareAddr`. Use `net.ParseMAC` and check for six or eight bytes respectively. See the [generated workstation example](../recordgen/testdata/native_upsert_test.go).
- PostgreSQL `ltree` paths use Go strings and support native ordering. To compose a hierarchy query, declare a [function returning table rows](https://github.com/mbriggs/grail/blob/1e16ea5d/docs/archive/AREL.md) with a predicate such as `path <@ root`. The [generated topics example](../recordgen/testdata/native_upsert_test.go) calls `Subtree("Top.Red").Order(Topics.ID.Asc()).All(ctx, db)`. This includes `Top.Red.Berry` and excludes `Top.Reddish`.
- A PostgreSQL `hstore` maps to `pgtype.Hstore` (`map[string]*string`). Use `value, present := profile.Settings["language"]` to distinguish a missing key from a present key with a NULL value. On a nullable column, a nil field pointer means SQL NULL. An empty map stores an empty document. [Generated models](../recordgen/testdata/native_upsert_test.go) track edits to both map entries and the strings they point to.
