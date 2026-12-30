> **Historical record.** This document describes an earlier checkout. For current contracts see the [package map](../../DESIGN.md#system-map) and [Guides](../../examples/guides).

# Active Record comparison

Grail uses schema-generated records and explicit database handles. These notes compare selected behaviors with the checkout under `../rails/activerecord/lib/active_record`. The tests run Grail against real databases. The Ruby files serve as references.

## What changes for applications

PostgreSQL callers should replace `record.Database` with `record.DB`.
The interface now requires Query, QueryRow, Exec and Begin. Pass the pgx
pool, connection or transaction directly. Wrappers that previously forwarded
only Query must forward the other methods too. Embedding a native handle
does not give Grail ownership of its transaction callbacks. Use the handle
passed to `record.Transaction` for managed callbacks. SQLite keeps its own
`sqlite.DB` interface.

Regenerate with `grail db:generate` or `grail db:generate --sqlite FILE`.
Move generated function calls to the table handle. The arguments and return
values stay the same. These methods replace the package functions.

| Previous | Current |
|---|---|
| `FindProduct`, `CreateProduct`, `UpdateProduct`, `DestroyProduct` | `Products.Find`, `Products.Create`, `Products.Update`, `Products.Destroy` |
| `ProductKey`, `DiffProduct` | `Products.Key`, `Products.Diff` |
| `InsertProducts`, `UpsertProducts` | `Products.InsertAll`, `Products.UpsertAll` |
| `BuildInsertProducts`, `BuildUpsertProducts` | `Products.BuildInsert`, `Products.BuildUpsert` |
| `FindOrCreateProduct`, `CreateOrFindProduct` | `Products.FindOrCreate`, `Products.CreateOrFind` |
| `UpdateProductCounters`, `UpdateProductCountersWhere` | `Products.UpdateCounters`, `Products.UpdateCountersWhere` |
| `TouchProduct`, `TouchProductLater`, `TouchProductWhere` | `Products.Touch`, `Products.TouchLater`, `Products.TouchWhere` |

A column named find becomes `Products.FindColumn`. A find_id association
becomes `Products.FindAssociation`. New and Save are reserved for the
[record lifecycle](#pending-and-saved-changes). A filtered relation exposes scoped operations only.
For example, use `Products.Where(...).DeleteAll` for a filtered delete.
A keyed `Products.Destroy` takes no scope.

1. Review each two-hop association before regenerating. Declare the paths in [grail.json](../../examples/sqlite/grail.json). Each direction defaults to read-only. [Link writes](AREL.md#through-associations) require a separate opt-in and a database key. [Inventory](../../examples/sqlite/placement_links_test.go) lets products change warehouse links. The reverse path stays read-only.
2. Migrate Stockroom before regenerating. For a regular non-null integer or bigint lock_version outside the primary key on a keyed table, generated writes own the column. Create starts at zero. Pass the loaded version after the complete key to Update, Touch and Destroy. A zero-row result means the version changed or the row disappeared. Handle record.ErrStale. An empty update checks the version and returns the current row without writing.
   Both `db:generate` and `db:generate --check` warn if a table has a
   `lock_version` column that cannot protect writes. A nullable column
   with `DEFAULT 0` still permits NULL. When porting a Rails counter,
   backfill existing NULLs, enforce `NOT NULL` and regenerate before
   relying on stale-write detection. An unrelated field with that name
   keeps its ordinary behavior. Tools can call `recordgen.CheckLockVersion`
   on each inspected table.
3. Review any bulk operations on versioned tables. Raw SQL, Arel mutations and relation bulk writes bypass the generated store. Include version predicates and increments when appropriate. No automatic callback runs.

Regenerate keyed tables for typed constructors such as `Products.Key` and `Warehouses.Key`. Regenerate PostgreSQL function scopes and tables whose primary keys fall outside the cursor types to add their membership readers. Function scopes now use the result model’s primary key order for `First`. Supply an explicit order or use `Take` to leave the query order untouched.

Regenerate tables with fields that collide with [relation methods](AREL.md#finding-records). The generator adds a `Column` suffix to column accessors such as `NoneColumn`, `ExcludingColumn`, `ExcludingQueryColumn`, `FindManyColumn` and `InOrderOfColumn`. Record fields keep their original names.

## Behavior and evidence

| Rails source | Grail behavior and checks |
| --- | --- |
| relation/query_methods.rb none, relation/calculations.rb and test/cases/null_relation_test.rb | [Empty scopes](AREL.md#empty-scopes) match [live Rails](../../record/pg/none_rails_test.go) without SQL for reads, calculations and filtered writes. [Stockroom](../../examples/store/none_test.go) covers touches and counters. [SQLite](../../examples/sqlite/none_test.go) covers direct and through preloads. |
| relation/query_methods.rb excluding and test/cases/excluding_test.rb | [Exclusion](AREL.md#excluding-records) by record or scope covers duplicates, filters and pages against [live Rails](../../record/pg/excluding_rails_test.go). [SQLite](../../examples/sqlite/excluding_test.go) exercises collated composite keys in preloads and deletes. |
| relation/query_methods.rb in_order_of and test/cases/relation/field_ordered_values_test.rb | [Value ordering](AREL.md#ordering-by-a-list-of-values) compares grouped values, NULLs, expressions, prior orders and unlisted rows with [live Rails](../../record/pg/value_order_rails_test.go). [Inventory](../../examples/sqlite/value_order_test.go) prioritizes a region and keeps warehouses in other regions. |
| relation/finder_methods.rb find_with_ids, find_some and find_some_ordered | [FindMany](AREL.md#finding-several-records-by-key) compares request order, explicit order, filters and missing IDs with [live Rails](../../record/pg/membership_rails_test.go). [SQLite warehouses](../../examples/sqlite/finder_test.go) use composite keys and [Stockroom](../../examples/store/finder_test.go) exercises generated keys and preloads. Grail applies page bounds consistently even for a single key. [Grouped SQLite lookups](../../examples/sqlite/finder_test.go) and [PostgreSQL numeric keys](../../recordgen/testdata/association_test.go) check distinct requests that compare equal in SQL. |
| relation/finder_methods.rb include? and member?, test/cases/finder_test.rb | [Contains](AREL.md#checking-membership) compares composite keys, pages and grouped joins with HAVING against [live Rails](../../record/pg/membership_rails_test.go). [Stockroom](../../examples/store/finder_test.go) checks DISTINCT ON representatives, [SQLite](../../examples/sqlite/finder_test.go) checks mixed collations, and [generated models](../../recordgen/testdata/association_test.go) check array keys and missing primary keys. [PostgreSQL functions](../../recordgen/source_test.go) keep result keys and reject batching. |
| relation.rb update_counters and touch_all | [Grouped writes](AREL.md#grouped-writes) share primary key selection with update_all. [Live Rails](../../record/pg/counters_rails_test.go) checks versioned rows. [Stockroom](../../examples/store/finder_test.go) and [SQLite inventory](../../examples/sqlite/counters_test.go) check page membership and statement counts. |
| relation.rb empty?, any?, one?, many? and limited_count, test/cases/relations_test.rb | [Page cardinality](AREL.md#checking-how-many-rows-match) compares paginated results and HAVING with and without GROUP BY against [live Rails](../../record/pg/calculation_rails_test.go). [Stockroom](../../examples/store/calculation_test.go) and [SQLite inventory](../../examples/sqlite/calculation_test.go) distinguish an empty input group from None inside EXISTS. Grail caps the count at two even when the page has a larger explicit limit. [PostgreSQL](../../examples/store/none_test.go) and [SQLite](../../examples/sqlite/none_test.go) check zero-limit reads and calculations without a database handle. |
| relation/calculations.rb and test/cases/calculations_test.rb | [Scalar calculations](AREL.md#calculations) and grouped aggregate expressions match [live Rails](../../record/pg/calculation_rails_test.go) for distinct values, pagination, empty inputs and NULLs. Grouped results are ordered Go rows with explicit keys. [PostgreSQL](../../examples/store/calculation_test.go) and [SQLite](../../examples/sqlite/calculation_test.go) retain native numerical types. |
| relation/calculations.rb and test/cases/calculations_test.rb | [Pick and Pluck](AREL.md#picking-and-plucking-values) compare ordered IDs, multi-column reads, distinct values, pagination and NULLs with [live Rails](../../record/pg/projection_rails_test.go). [SQLite](../../examples/sqlite/projection_test.go) also checks native expressions and scan errors. Pick preserves LIMIT 0 and reports a missing row separately from SQL NULL. |
| secure_token.rb and test/cases/secure_token_test.rb | [Subscription tokens](https://github.com/mbriggs/grail/blob/14d659ed/docs/archive/COVERAGE-HISTORY.md#subscription-token-rotation) use an insert default and a unique index. The same DELETE accepts Rails-generated and PostgreSQL-generated values. |
| store.rb and test/cases/store_test.rb | [Order preferences](#structured-preferences) compare key changes, reversion and stale saves with Rails JSONB accessors. |
| enum.rb and test/cases/enum_test.rb | [Order states](#integer-and-string-enums) compare defaults, changes, invalid labels, NULL and unknown codes on PostgreSQL and SQLite. |
| activemodel/lib/active_model/attributes/normalization.rb and test/cases/normalized_attribute_test.rb | [Generated accounts](https://github.com/mbriggs/grail/blob/14d659ed/docs/archive/COVERAGE-HISTORY.md#email-normalization) share an explicit email rule for assignment and typed lookup. Loading and raw SQL preserve stored spelling. |
| token_for.rb and test/cases/token_for_test.rb | [Generated reset links](https://github.com/mbriggs/grail/blob/14d659ed/docs/archive/COVERAGE-HISTORY.md#reset-link-revisions) bind a lifetime and recheck the account revision. The shop encrypts its own payload and enforces the revision in the write. |
| signed_id.rb and test/cases/signed_id_test.rb | [Placement selectors](https://github.com/mbriggs/grail/blob/14d659ed/docs/archive/COVERAGE-HISTORY.md#signed-placement-selectors) exchange scalar and composite IDs with Rails. Applications combine typed verifiers with scoped Contains checks and handle missing rows separately from invalid tokens. |
| relation.rb find_or_initialize_by, test/cases/relations_test.rb | [Warehouse slot editing](../../examples/sqlite/README.md#edit-one-warehouse-slot) uses Take and generated New. [Rails and SQLite](https://github.com/mbriggs/grail/blob/14d659ed/docs/archive/COVERAGE-HISTORY.md#warehouse-placement-drafts) agree on composite owner selection, defaults, saved edits and a contested insert. |
| relation.rb find_or_create_by and create_or_find_by, test/cases/relations_test.rb | [Generated lookups](AREL.md#find-or-create) use ON CONFLICT DO NOTHING with RETURNING and read again on conflict. Both lookup orders on both engines reported creation only on the first call in [Grail](../../record/pg/lookup_test.go) and live Rails. Match equalities override creation defaults. Repeated match columns are rejected. PostgreSQL transaction fallback reads lock the matching row. |
| relation/finder_methods.rb, relation/query_methods.rb and test/cases/finder_test.rb | [Finders](AREL.md#finding-records) support composite keys, negative positions, exactly-one checks and paginated tails. Unlike Rails take(2), Sole preserves a narrower existing limit. First keeps the database order when there is no generated primary key or explicit order. Tail finders require an order. |
| relation/query_methods.rb associated and missing, test/cases/relation/where_chain_test.rb | [Association joins](AREL.md#matching-owners-by-association) compare repeated matches, self references and missing targets against [live Rails](../../record/pg/association_join_rails_test.go). Generated [PostgreSQL](../../recordgen/testdata/association_test.go) and [SQLite](../../examples/sqlite/associations_test.go) tests cover composite keys in both directions. |
| associations/preloader/batch.rb and associations/eager_test.rb | [Shared preload branches](AREL.md#association-behavior) retain nested records and query counts in [SQLite inventory](../../examples/sqlite/associations_test.go) and [PostgreSQL](../../recordgen/testdata/association_test.go). Reuse a scoped value to combine branches. |
| associations/preloader/association.rb and associations/preloader/branch.rb | [Inverse identity](AREL.md#inverse-identity) covers duplicate owners, repeated paths and query counts on [generated PostgreSQL records](../../recordgen/testdata/association_test.go) and [SQLite inventory](../../examples/sqlite/associations_test.go), including 0–16 inverse round trips and a partial direct query. |
| associations/through_association.rb and associations/has_many_through_association.rb | [Generation policy](../../recordgen/through_test.go) checks opt-ins and uniqueness. [Generated tests](../../recordgen/testdata/association_test.go) cover duplicate reads, composite endpoints and rejection of ambiguous deletes. |
| relation/finder_methods.rb and relation/query_methods.rb | Exists respects limit and offset. Reorder replaces ordering. Keep an earlier immutable relation for removing filters. No general unscope. |
| relation.rb and relation/batches.rb | [Scoped writes](../../arel/persistence_test.go) require a table and filters. Arel supports batch inserts, named constraints and partial conflict targets. [FindEach and FindInBatches](AREL.md#cursor-batching) walk generated relations with mixed-direction keysets. [InBatches](AREL.md#writing-batches) yields exact keys by default on both engines. Rails defaults to ranges on unconstrained tables. Grail requires UseRanges for those scans. |
| insert_all.rb and test/cases/insert_all_test.rb | [Bulk writes](AREL.md#generated-bulk-writes) return complete records. [PostgreSQL](../../examples/store/bulk_test.go) and [SQLite](../../examples/sqlite/bulk_test.go) cover conflict handling, timestamps and versions. [Generated model tests](../../recordgen/testdata/index_test.go) verify per-call timestamp suppression, explicit values and database defaults on both engines. [Named index lookup](AREL.md#named-conflict-targets) includes expression and partial indexes. [Statement builders](AREL.md#choosing-bulk-results) support custom projections and writes without RETURNING. [CreateFrom](AREL.md#creation-attributes-from-a-scope) uses where_clause.rb equality extraction, relation.rb scope_for_create and insert_all.rb merge order. Ordinary joins and through associations are rejected. Grail has no implicit STI inheritance column. |
| insert_all.rb configure_on_duplicate_update_logic and PostgreSQL and SQLite adapter build_insert_sql | [UpdateSet](AREL.md#conditional-conflict-updates) supports typed conflict assignments, including fields absent from the input. As with Rails custom updates, the caller owns update timestamps. Grail preserves managed lock_version increments and supports conditional updates via UpdateWhere. Use Insert to skip duplicates. |
| counter_cache.rb, relation.rb update_counters, locking/optimistic.rb and test/cases/locking_test.rb | [Atomic counters](AREL.md#atomic-counters) use signed deltas, optional timestamp touches and one version increment. [Rails 8.2.0.alpha and Grail](../../record/pg/counters_rails_test.go) run the same PostgreSQL transitions on session-local tables. Set GRAIL_RAILS_ROOT and GRAIL_TEST_URL with the Ruby pg gem installed. Generated writes return the database row. [Association recounts](AREL.md#reconstructing-counters) cover scoped, composite, self-referential and through paths. [Campfire](../../examples/campfire/chat/history_test.go) checks the room count across message writes and deletions. |
| persistence.rb and locking/optimistic.rb | [Stockroom](../../examples/store/store_test.go) checks no-op updates, explicit touch, stale update and delete, and a stock transition under a row lock. [Named and filtered touches](AREL.md#touching-timestamps) include updated_at and updated_on. Preserving a version retains the expected-version check. Grail reports a stale match as ErrStale where Rails returns false. |
| attribute_methods/dirty.rb, activemodel/dirty.rb and test/cases/dirty_test.rb | [Pending and saved changes](#pending-and-saved-changes) cover typed values, nullable fields, custom comparisons and reverts. [Stockroom](../../examples/store/store_test.go) tests trigger-adjusted counts. [SQLite inventory](../../examples/sqlite/stock_test.go) separates name and stock edits. |
| transactions.rb and transaction.rb | [Transaction callbacks](#transaction-callbacks) follow savepoints in [PostgreSQL](../../record/pg/transaction_test.go) and [SQLite](../../record/sqlite/transaction_test.go). [Cross-connection callbacks](../../record/pg/commit_group_test.go) wait on explicit handles, including a mix of both engines. |
| connection_adapters/postgresql_adapter.rb and test/cases/adapters/postgresql/citext_test.rb | [Compiled PostgreSQL models](../../recordgen/testdata/native_upsert_test.go) preserve spelling through case-insensitive domain and array filters. A live Rails 8.2.0.alpha comparison returned the same `Ada@Example.org`, retained a case-only edit to the first alias and reported `email_format` on invalid input. A user enum named `int4` stays writable even as `lock_version`. Only an eligible native 32-bit or 64-bit integer, including a domain over one, enables the version increment. |
| postgresql_adapter.rb and test/cases/adapters/postgresql/ltree_test.rb | [Generated topics](../../recordgen/testdata/native_upsert_test.go) preserve native PostgreSQL paths, defaults, domains and arrays. [SQL function scopes](../../recordgen/source_test.go) use qualified descendant and pattern operators outside the application search path. |
| postgresql/oid/interval.rb and test/cases/adapters/postgresql/interval_test.rb | [Generated subscriptions](../../recordgen/testdata/native_upsert_test.go) preserve separate month, day and elapsed values, domain and array defaults, and mixed signs. [Native PostgreSQL comparisons](../../recordgen/interval_test.go) cover all 49 interval field and precision declarations. A live Active Record comparison covered sums and averages with duplicate durations, distinct inputs, NULLs, offset and zero limit. An empty sum yields a valid zero interval in Go and numeric zero in Ruby. Infinite intervals remain open. |
| activemodel/type/time.rb, helpers/time_value.rb and test/cases/time_precision_test.rb | [Generated shifts](../../recordgen/testdata/native_upsert_test.go) keep midnight and 24:00 distinct, defer LOCALTIME to insertion and handle arrays and domains. [PostgreSQL comparisons](../../recordgen/defaults_test.go) check all 49 pairs of source and column precision. Grail preserves PostgreSQL rounding for defaults and writes. |
| postgresql/oid/bit.rb and test/cases/adapters/postgresql/bit_string_test.rb | [Generated switches](../../recordgen/testdata/native_upsert_test.go) compare defaults against PostgreSQL, save in-place edits and paginate on mutable bit strings. [Live Rails](../../record/pg/dirty_rails_test.go) checks all 4,096 transitions among NULL and strings up to five bits. [Significant bit comparisons](../../record/pg/bits_test.go) ignore PostgreSQL padding in scalars and arrays. |
| connection_adapters/postgresql/oid/cidr.rb, macaddr.rb and test/cases/adapters/postgresql/network_test.rb | [Live comparison](../../record/pg/dirty_rails_test.go) covers all 17,730 pairs of IPv4 and IPv6 prefix widths and case-only MAC edits. [Generated PostgreSQL records](../../recordgen/testdata/native_upsert_test.go) cover address defaults, arrays, in-place edits, NULLs and mutable batch cursors. Grail accepts typed addresses, leaving invalid string handling to the caller. |
| connection_adapters/postgresql/oid/hstore.rb and test/cases/adapters/postgresql/hstore_test.rb | [Live Rails writes and dirty fields](../../record/pg/dirty_rails_test.go) and [generated profiles](../../recordgen/testdata/native_upsert_test.go) cover PostgreSQL hstore defaults, NULLs, escaping, arrays, domains and in-place edits. Use string keys and nullable string values directly. Rails also casts other inputs to strings. |
| test/cases/adapters/postgresql/xml_test.rb | [Generated PostgreSQL model](../../recordgen/testdata/native_upsert_test.go) covers NULL, save, projection, bulk update, reload and conflict updates. [Negative compilation tests](../../recordgen/source_test.go) reject direct XML lowercasing, pattern matching and inequalities. Base column operations still depend on PostgreSQL operator support. |
| sanitization.rb and connection_adapters/postgresql_adapter.rb | EscapeLike quotes literal search terms. Constraint matches SQLSTATE and constraint name through wrapped errors. Apps choose the resulting domain error. |

Generated relation variables remain shared and must be treated as read-only. [D100](DECISIONS.md#d100-where-do-generated-associations-stop) keeps generated associations within a package. Across domains use [explicit batch reads](record.md#connected-package-comparison), typed joins or a SQL view owned by the consumer. Custom extension mappings and broad date handling remain open.

## Structured preferences

The [generated shop exercise](../../cmd/grail/testdata/preferences.go) adds
editable methods beside the generated record. It stores preferences in
PostgreSQL JSONB or SQLite TEXT. Each read decodes an independent draft.
For an order preference loaded as `row`, a gift-wrap edit looks like this.

```go
draft, err := row.Preferences()
if err != nil {
    return err
}
if err := draft.SetGift(new(true)); err != nil {
    return err
}
edit, err := row.WithPreferences(draft)
if err != nil {
    return err
}
saved, err := OrderPreferences.Save(ctx, db, edit)
```

Compare the values returned by `Gift()` on the original and edited drafts
for a pending change. For a saved change, compare the original with the
draft read from `saved`. Its own revision already reflects the write.
A missing key and JSON null both return nil. Check map membership when
presence matters. `OrderPreferences.Changes(edit).Changed(OrderPreferences.Settings)`
asks whether the whole document changed.

Apply the draft to the same row you read. The version check on that row
rejects a competing save, including an edit to a different key. Reload
and reconcile on `record.ErrStale`. Attaching an old draft to a newly
loaded row would discard this protection.

## Integer and string enums

For application-defined codes, keep the SQL value on the record. Give
stable codes names in the application. A change in declaration order
must never change the meaning of existing orders.

```go
const shipped int64 = 30
const courier = "C"

sent := Orders.Where(Orders.Stage.Eq(shipped), Orders.Carrier.Eq(courier))
remaining := Orders.Where(Orders.Stage.IsDistinctFrom(shipped))
```

Rails' `Order.not_shipped` includes orders without a stage. Use
`Orders.Stage.Ne(shipped)` for `Order.where.not(stage: :shipped)`, which
excludes NULL. An unfamiliar non-NULL code matches both negative filters.

For user input, [look up both labels](../../cmd/grail/testdata/order_states.go)
and check each map's presence flag before assigning either value. Use
one label per code for a reversible mapping. A nil pointer means SQL
NULL. A non-nil pointer with no known label can mean another deployment
added a state. Preserve it when editing unrelated fields. A SQL CHECK
can restrict all writers when the database owns the set of allowed
values. [Campfire](../../examples/campfire/chat/involvement.go) further
restricts notification choices by room kind.

## Pending and saved changes

The [live comparison](../../record/pg/dirty_rails_test.go) exercises Rails 8.2.0.alpha Active Model with a nullable name, repeated stock edits, selective restoration and previous changes. Set `GRAIL_RAILS_ROOT` to the Rails checkout to run it.

Generated keyed tables support `Save(ctx, db, row)`. A draft from New
inserts, including ordinary required fields even at zero. Unedited default
values stay with the database. A full row remembers the key, lock version
and writable values from its last read or write. Computed columns stay on
the public row. Only computed primary keys also enter the private revision.
Save compares writable fields to
that revision and returns a freshly scanned row. Edits to a persisted key,
managed version or generated column cannot redirect a write or set its
version. Keep the returned value. The original draft still represents an
insert, and the proposal keeps its previous revision.

For SQLite text columns, regenerate models to pick up double-quoted
strings, signed decimal integers in the int64 range and boolean defaults.
A quoted `'007'` stays `"007"`. In a live Active Record comparison,
`DEFAULT 007`, `DEFAULT (-0005)` and `DEFAULT FALSE` started as `"007"`,
`"-0005"` and `"f"` on a draft. SQLite returned `"7"`, `"-5"` and `"0"`.
Grail uses those stored values from the start so [clearing the fields](../../recordgen/testdata/sqlite_test.go)
to an empty string or SQL NULL counts as an edit. For real numbers and
computed defaults, use explicit assignments to override the database.
For [JSON input](../../recordgen/testdata/rules_test.go), keep the submitted
keys until insertion. If a nullable threshold defaults to a SQL expression,
an absent key and an explicit null can both leave the draft field nil.
Omit the assignment for an absent key. For a submitted value, pass
`RestockRules.Units.SetPtr(row.Units)` to `Create` so nil writes SQL NULL.

For PostgreSQL numeric columns, `New` preserves finite decimal literals
without a floating-point conversion. Each draft owns its coefficient.
The [compiled tests](../../recordgen/testdata/native_upsert_test.go) cover
Rails' `defaults_test.rb` value of 2.78 and the 21-digit decimal from
`adapters/postgresql/schema_test.rb`. In a live comparison, Rails started
with 145 for `numeric(4,-1) DEFAULT 145` and reloaded 150. Grail starts
with 150 to match the [database coercion](../../recordgen/numeric_test.go).

Regenerate PostgreSQL models to pick up decimal literals assigned to
`smallint`, `integer` and `bigint` columns. PostgreSQL rounds ties away
from zero before checking the destination width. In a live comparison,
Active Record started `DEFAULT -0.5` at 0 and `DEFAULT 2.5` at 2, then
reloaded -1 and 3. Grail starts at -1 and 3, so clearing the first field
to NULL and setting the second to zero both survive `Save`. Defaults with
an intermediate precision or floating-point cast still belong to the
database. Use explicit assignments to override those expressions.

For SQLite `INTEGER` and `REAL` fields, regenerate to pick up numeric
defaults in quotes, exponent notation and unquoted `TRUE` or `FALSE`.
In a live Active Record comparison, `INTEGER DEFAULT 3e2` and
`INTEGER DEFAULT ' 7.5e1 '` started as nil and 7, then reloaded as
300 and 75. Grail starts with 300 and 75. [Saving zero or NULL](../../recordgen/testdata/sqlite_test.go)
over those defaults now records the edit. A fractional default such as
2.75 requires a field capable of holding it. Grail leaves it to SQLite
on an integer column, where scanning the stored fraction into int64 fails.

For SQLite columns generated as `any` or `*any`, regenerate to use
[dynamic literal defaults](../../recordgen/testdata/sqlite_test.go). Ordinary
`ANY` and `NUMERIC` apply numeric affinity, so `DEFAULT '007'` starts
as `int64(7)`. An untyped column or a `STRICT` table's `ANY` keeps
`"007"`. Each draft owns its BLOB bytes. A live Rails comparison with
`data ANY DEFAULT X'01FF'` started at nil and restored the BLOB when
saving an explicit nil on a new record. Grail starts with the bytes,
so setting `draft.Data = nil` saves SQL NULL on either table type.
Use explicit assignments for expressions and numbers outside the
supported literal range.

SQLite interprets `0xFF_FF` as 65535 and `0xffffffffffffffff` as -1.
Quoted `'0xFF_FF'` stays text. The generator applies those rules before
converting the value to the field type. A live Rails draft started with
nil for `mask INTEGER DEFAULT 0x8000000000000000` and
`quota INTEGER DEFAULT 1_000`. Assigning nil to both fields still saved
the defaults. Grail starts with the stored integers, so clearing either
field [saves SQL NULL](../../recordgen/testdata/sqlite_test.go). Regenerate
models after upgrading to pick up these defaults.

For PostgreSQL scalar domains, `Column.SQLType` keeps the declared name and
`Column.DomainBase` records the underlying type with its modifiers. This
extends Rails' `adapters/postgresql/domain_test.rb` scenario to drafts.
With a nested domain over `numeric(10,2)` inheriting `DEFAULT 2.785`, Rails
started with nil and reloaded 2.79. Grail starts with 2.79. The compiled
tests also compare column overrides, timestamp precision and enum labels
against rows inserted with the fields omitted.

For PostgreSQL UUIDs, the [compiled model](../../recordgen/testdata/native_upsert_test.go)
and live Rails both started with a fixed reference and an unset primary key.
The all-zero UUID is a valid value. PostgreSQL supplies `gen_random_uuid()`
on each insert, as in Rails' `adapters/postgresql/uuid_test.rb`. The Grail
test saves the same draft twice, clears its reference, edits a UUID array
and uses the second returned key to update and reload that record.

Floating-point drafts use the width of the generated field. On PostgreSQL
the [compiled tests](../../recordgen/testdata/native_upsert_test.go) include
NaN and infinity from Rails' `schema_dumper_test.rb`, negative zero and
real arrays. Inspection requests round-trip float output within the
transaction, even if the caller has reduced `extra_float_digits`.

On SQLite, live Rails initialized a nullable `DEFAULT -1.25e-6` field
to nil. Assigning nil then saved the nonzero default. Grail initializes
the draft to the stored number so the same edit saves SQL NULL.
The [shared save tests](../../recordgen/testdata/index_test.go) also replace
a required floating-point default with zero on both engines.

For binary defaults, live Rails and Grail preserve the bytes of
`varbinary_default` and `0xDEADBEEF` from Rails' `defaults_test.rb`
on both PostgreSQL and SQLite. The [generated models](../../recordgen/testdata/index_test.go)
also check NUL, a quote, a backslash and a non-UTF-8 byte. Each draft
owns its buffers. PostgreSQL inspection requests hex bytea output within
its transaction. SQLite decodes explicit `X'...'` literals. An empty BLOB
stays distinct from SQL NULL in [batch cursors](../../record/sqlite/key_test.go)
and [nullable dynamic fields](../../recordgen/testdata/sqlite_test.go). A loaded
`*any` is nil for SQL NULL. For an empty BLOB it points to a non-nil
`[]byte{}`, so copying the value into another row preserves its storage class.

SQLite BLOB columns can also have text or numeric defaults. For example,
`BLOB DEFAULT '0xDEADBEEF'` supplies the literal characters. In a live
Active Record comparison, `BLOB DEFAULT 007` gave the draft "007" and
reloaded as the integer 7. Grail initializes the byte slice with "7",
matching a Go scan of that row. Both implementations preserve an explicit
NULL or empty byte string on insert. Regenerate models to pick up the
[SQLite draft fix](../../recordgen/testdata/sqlite_test.go).

For PostgreSQL JSON and JSONB, `New` gives each draft its own
`json.RawMessage` bytes. The [compiled test](../../recordgen/testdata/native_upsert_test.go)
uses the permissions and nested list defaults from Rails'
`adapters/postgresql/json_test.rb`. In both live Rails and Grail, editing
one draft leaves the next intact and clearing permissions saves SQL NULL.
Grail keeps the bytes pgx reads, including duplicate keys and exact numbers
for JSON. PostgreSQL normalizes JSONB before Grail sees it.

For a nullable column, pgx reads SQL NULL and the JSON literal `null` as
a nil pointer. Leaving that pointer untouched on a draft lets PostgreSQL
apply its default. To force SQL NULL over a JSON `null` default, pass
an explicit column `Null()` assignment to `Create`. Non-nullable fields
and JSON array elements retain the four bytes of `null`.

For PostgreSQL arrays, Rails' `adapters/postgresql/array_test.rb` checks
`[4, 4, 2]`, string arrays and empty arrays. Live Rails and Grail drafts
matched those values. Grail uses pgx during generation to decode quoted
one-dimensional array literals of integers, floats, booleans, text, varchar, char,
enums, UUIDs, bytea, JSON, JSONB, dates, timestamps and finite decimals. Empty arrays stay distinct from SQL NULL.
The [generated application](../../recordgen/testdata/native_upsert_test.go)
edits slices and decimal coefficients in place, checks the original and
a fresh draft, and saves an explicit NULL over an empty array default.

For `DEFAULT ARRAY[4, 4, 2]`, live Rails returned nil until reload.
Grail applies its scalar literal rules to each constructor element
so a draft can override that default with SQL NULL. The generated tests
compare integer, text, boolean and decimal constructors to PostgreSQL.
If any element needs computation, as in `ARRAY[now()]`, the database
supplies the whole array. Unsupported casts, unusual lower bounds,
multidimensional arrays and NULL elements also stay database defaults.
A generated slice cannot preserve arbitrary bounds or dimensions.

For PostgreSQL `varchar(n)` defaults, including array elements, Grail
counts characters and drops only spaces beyond the declared width.
In a live Rails comparison, `varchar(2) DEFAULT 'xy '` retained the space
until reload. Grail drafts start with `"xy"` to match the stored value.
If non-space characters exceed the width, PostgreSQL handles the default
at insert time.

For `char(4) DEFAULT 'é'`, a live Rails draft started with `"é"` and
reloaded as `"é   "`. Grail starts with the padded value, including in
arrays. Assigning `""` before `Save` writes a blank that reads back as
four spaces. A nullable field can likewise override its default with
SQL NULL. PostgreSQL's unbounded `bpchar` keeps its original length.

For PostgreSQL enums, `New` recognizes a quoted label cast to the resolved
type and checks membership in the catalog. In a live comparison with
Rails' `test/cases/adapters/postgresql/enum_test.rb` scenario, both drafts
started with `in progress` and `O'Connor`. Editing the first value and
clearing the second persisted `live` and SQL NULL. [Generated enum
tests](../../recordgen/testdata/native_upsert_test.go) also check that drafts
and revisions own independent pointers.

Fixed ISO dates and timestamps become UTC `time.Time` values in generated
drafts. In a live Rails comparison on both engines, a February 29 date
and an offset timestamp were present before insert. Clearing the timestamp
persisted NULL. A separate `CURRENT_TIMESTAMP` default first appeared after
insert. The [shared tests](../../recordgen/testdata/index_test.go) compare drafts
to stored values. [PostgreSQL tests](../../recordgen/testdata/native_upsert_test.go)
check rounding on both sides of the PostgreSQL epoch. Arrays use the same
rule as scalar columns. Live Rails preserved half-millisecond ties in
a `timestamp(3)[]` draft until reload. Grail initializes the draft with
PostgreSQL’s rounded values so clearing the array or editing one element
compares against the stored default. The tests also cover a leap date
and two instants in the repeated local hour of a `timestamptz[]` default.
PostgreSQL inspection uses ISO dates and UTC within its own transaction,
leaving the caller’s session settings intact. SQLite retains the stored
precision. Its draft and scan paths share the same literal parser.
For example, clearing a nullable `DATETIME DEFAULT '2024-02-29 09:30'`
on a new draft saves SQL NULL. A live Active Record comparison and the
[generated SQLite test](../../recordgen/testdata/sqlite_test.go) also cover
a T separator and a double-quoted timestamp with a +05:45 offset.
Cross-type casts, non-ISO formats and infinite timestamps stay with the
database. Regenerate after changing defaults.

On SQLite, Rails and Grail both read a quoted `'1'` boolean default as
true. Grail applies numeric affinity before using Go's `database/sql`
boolean conversion. A live Rails draft started with nil for
`BOOLEAN DEFAULT (1e0)` and saved true after an explicit nil assignment.
Grail starts with true and saves SQL NULL for the same edit. Regenerate
models to pick up these defaults. [Driver comparisons](../../recordgen/defaults_test.go)
also check rejected spellings such as `'off'`, which fail a Go bool scan.

Rails left `DEFAULT ((7))` unset on the draft in the live comparison.
Grail recognizes the parenthesized integer so callers can override it with
zero. The [shared draft tests](../../recordgen/testdata/index_test.go) compare
these defaults against the database's own insert result.

When a required field or an automatic timestamp declares `DEFAULT NULL`,
Grail treats that literal as an absent default. Save sends
required zero values and the store fills omitted timestamps. PostgreSQL
can show a different cast in the catalog. For example, it reports
`NULL::character varying` for `varchar(100) DEFAULT NULL`. Regenerate
after upgrading if a required field uses such a default. A live check
of Rails' `timestamp.rb` on PostgreSQL and SQLite filled `created_at` and
`updated_on` while preserving a fixed `updated_at` default. The
[generated model tests](../../recordgen/testdata/index_test.go) exercise this
case on both engines. Grail also honors an explicit `CreatedAt.Null()`
assignment on Create. It leaves computed SQL defaults to the database,
even when the expression could evaluate to NULL.

An unchanged proposal performs a keyed read. This detects stale versions
even when Rails would skip the write and its lock check. An update with
no lock column merges disjoint edits and returns the current database
values. The [generated histories](../../recordgen/testdata/index_test.go)
exercise both engines. A revision describes what a statement observed.
A later rollback can invalidate it.

Call `Products.Changes(proposal)` before Save to inspect edits against
the draft defaults or loaded revision. Like Rails’ `changes_to_save`,
it describes pending edits. It omits computed columns, managed versions
and changes to a persisted primary key. An untracked value has no baseline,
so Changes returns an empty diff and Save rejects the value. A successful
Save returns a clean record. See how [Stockroom](../../examples/store/inventory/revision_input_test.go) checks the new revision and rejects a stale save.

Changes performs no SQL and retains only changed names. For an in-place
edit, request an independent copy of the tracked columns when you need
their previous values.

```go
if Products.Changes(product).Changed(Products.Name) {
    original, ok := Products.Original(product)
    if ok {
        log.Printf("renamed %q to %q", original.Name, product.Name)
    }
}
```

Original copies all tracked fields, including large files. It returns the
initial defaults for a draft and the last loaded or saved revision for a
persisted row. The copy is untracked and omits associations and non-key
computed fields. Untracked input returns the zero row and false. Regenerate
records when upgrading. A column named `original` now uses `OriginalColumn`
on the table handle and keeps `Original` on the row.

Apply permitted input only. A Go copy shares public slices and pointers.
The private revision owns independent mutable storage, but a shallow copy
cannot preserve your own before-image for in-place edits. Use Diff on
independent values. To attribute a transition to this transaction, read
the original under lock, as [Stockroom](../../examples/store/inventory/product.go)
does. Check the submitted version against that row before applying input.

```go
proposal := old
proposal.InventoryCount = count
saved, err := Products.Save(ctx, tx, proposal)
if err != nil {
    return err
}
actual := Products.Diff(&old, &saved)
if actual.Changed(Products.InventoryCount) && old.InventoryCount == 0 && saved.InventoryCount > 0 {
    return saved.enqueueRestocks(ctx, tx)
}
```

Inspect `actual.Names()` for the changed columns in schema order. The generated method compares the two supplied non-nil rows in memory, including generated columns, timestamps and lock versions. It skips associations. The caller supplies the same record at two points in time. Use loaded rows with all columns present. The result reflects exactly what the database returned. Reload if a later statement or trigger can change it again. The outer transaction can still roll back.

Read before and after values directly from the two rows. This replaces
`record.ChangeFor` and `record.NullableChangeFor`. The same [comparison
rules](../../record/pg/changes_test.go) apply to Diff, Save and the individual
elements of PostgreSQL arrays.

| SQL type | What counts as equal |
| --- | --- |
| `DATE` | Same calendar day in each value’s own location |
| PostgreSQL `timestamp` and `timestamptz`, SQLite datetime or timestamp | Same instant |

Midnight UTC can fall on the previous day in Toronto, so converting between the two
locations can change a date. It never changes a timestamp. As in Rails, Grail stores
UTC in a PostgreSQL `timestamp` column. Comparisons use the supplied precision before
database rounding. The [generated PostgreSQL test](../../recordgen/testdata/native_upsert_test.go)
and [TestTimestampZone](../../record/pg/instant_test.go) cover both column types.

PostgreSQL numeric values and array elements compare by exact decimal
value. As in Rails, assigning `1.25` to a loaded `1.250` leaves the record
clean. A scale-only save leaves timestamps and the lock version alone.
Use explicit `Update` assignments to write a different display scale on
an unconstrained numeric column. Grail compares values before PostgreSQL
rounds them to a column's declared scale.

PostgreSQL ranges, multiranges and their arrays compare each endpoint
using its column type's rules. For example, the two occurrences of 01:30
during a fall clock change compare equal in `tsrange` and differ in
`tstzrange`. An explicit infinity differs from an unbounded endpoint.
Changing an inclusive bound to exclusive counts as an edit. Changing
the unused value behind an unbounded endpoint has no effect.
Rails' `postgresql/oid/range.rb` casts each bound through its subtype
and maps an empty range to nil. Grail retains PostgreSQL's distinction
between empty and NULL and supports exclusive lower bounds. Comparisons
precede server normalization of degenerate intervals and merging of
overlapping intervals. See the [PostgreSQL comparison](../../record/pg/range_test.go)
and [generated Save test](../../recordgen/testdata/association_test.go).

For literal range defaults, `New()` uses the bounds PostgreSQL recorded
in the catalog. Thus `int4range DEFAULT '(0,10]'` starts at 1 and ends
before 11. The [generated draft test](../../recordgen/testdata/association_test.go)
compares these values in SQL, then saves an explicit NULL over the default.
The same decoder handles arrays and multiranges. Computed defaults and
unsupported bounds, such as dates beyond four digits, stay in PostgreSQL.
For [nullable scalar multiranges](DECISIONS.md#d14-nullable-postgresql-multiranges-use-nil-slices),
read the field directly or use `record.Pluck`. A nil slice means SQL NULL
and an empty non-nil slice means an empty set.

Two NaNs of the same float type are equal, including in `[]float32`
and `[]float64`. PostgreSQL geometric values and their arrays compare each
coordinate and coefficient by the same NaN rule. Order matters. A nil slice and an empty slice differ.
[Live Active Record](../../record/pg/dirty_rails_test.go) and [generated PostgreSQL
rows](../../recordgen/testdata/native_upsert_test.go) exercise these cases.
Other values use Go deep equality, so byte content matters and text
comparisons ignore database collations. Choose application-specific equality
before constructing an assignment. Keep slices, pointers and other
referenced values immutable while using assignments. Copy mutable
data before editing in place. Save uses the private revision. Diff uses the two rows you pass in.

## Private values and custom types

[The link shortener trial](../../record/pg/encrypted_attribute_test.go) exercises
a nullable URL stored in a text column. Ecto's `Ecto.Type` URI example
separates input casting, the application value and the database value.
Rails `EncryptedAttributeType` serializes with its underlying type
before encryption and compares decrypted values for in-place changes.

The Go operation parses an HTTPS destination, lowercases its host and
preserves the escaped path and query. It compares that value with the
decrypted original. Only a real change produces a column assignment.
This matters because encrypting the same value twice produces different
ciphertexts. The operation decides that empty input clears the field.

| Edit | Changed | Lock version |
| --- | --- | ---: |
| Set an initial private URL | Yes | 1 |
| Change only the host's case | No | 1 |
| Change the query | Yes | 2 |
| Clear the URL to SQL NULL | Yes | 3 |
| Restore the first URL | Yes | 4 |

A live Active Record model with a custom attribute type and `encrypts`
matches both Go adapters on this history. PostgreSQL and SQLite use the
same explicit key dependency. They also test a previous key and reject
a tampered value before clearing it. No new record API, generator output
or production dependency is required. Each edit in the test loads a row,
calls `Update` and reloads for verification. An empty assignment list
executes a version-checked read. Build and allocation costs of generating
custom types remain unmeasured.

**Existing Rails data needs a migration plan.** The trial uses
[MessageEncryptor](../../signed/encryptor.go) envelopes. Active Record uses
a different message serializer and key derivation. A separate
[PostgreSQL cutover trial](../../record/pg/encrypted_cutover_test.go) lets Rails
decrypt a small table and sends the ordered export directly to Go over
a trusted local pipe. The export includes plaintext and must stay private.
An unreadable Rails value stops the export.

With old clients drained, one Grail transaction takes an exclusive table
lock, checks row count and strictly increasing IDs, then replaces each
URL in place only if its version and original ciphertext still match.
NULL stays NULL. A new row, a normal edit, a same-version raw edit and a
duplicate export entry each force a retry. The duplicate occurs after a
write and the test checks the original ciphertext survived rollback.
The fresh export preserves IDs and lock versions and reads back through
the typed store and Grail keys.

This costs a full in-memory export and one update per row under the lock.
Old clients must stay offline after commit. [D27](DECISIONS.md#d27-keep-encrypted-column-migrations-application-owned)
leaves migration strategy to the application. The trial covers neither
large backfills nor deterministic lookup.

## Deferred touches

Regenerate models and use the handle from a Grail transaction. Call the generated `Products.TouchLater` to refresh a parent after editing related rows. The call registers work without a database query and returns an error for an unmanaged handle. An explicit call keeps the parent choice in the application.

```go
err := record.TransactionFunc(ctx, db, func(tx pgx.Tx) error {
    p := inventory.Products
    product, err := p.Where(p.ID.Eq(productID)).ForNoKeyUpdate().First(ctx, tx)
    if err != nil {
        return err
    }
    if err := inventory.Subscribe(ctx, tx, product.ID, email); err != nil {
        return err
    }
    return inventory.Products.TouchLater(ctx, tx, product.ID, product.LockVersion)
})
```

A successful registration captures the requested columns, the expected version and the current UTC time. Pass the same `record.TouchOptions` as an immediate touch to choose a time or add columns. Reads inside the transaction see the old timestamps until the write runs. Existing Go values stay unchanged. Reload after commit to get the new version and timestamps.

- Repeated calls for the same model and key merge columns, use the last time, and preserve the lock version if any call requested it. Keep reference-backed key values immutable through commit. Matching uses Go key values, so use the canonical key read from the database for collated columns.
- A keyed immediate touch includes pending columns and removes the pending write. A successful generated destroy cancels it. Each successful keyed update or counter adjustment increments the deferred version expectation once. A touch registered with a version behind or ahead of the row still fails at commit. The deferred timestamp can precede the update time.
- Generated versioned stores use the primary keys from `RETURNING` to track scoped touches, counter adjustments and upsert conflicts. Each conflict update increments the version, even for unchanged values. Rails leaves the version alone on that conflict. Both apply the deferred timestamp at commit. SQLite can update the same row twice in one batch and both increments count.
- Regenerate SQLite models with timestamp keys. Generated DATETIME and TIMESTAMP keys use UTC at full precision, so a key from `time.Now()` and the same instant read back from SQLite share a pending touch. DATE keys retain the local calendar day.
- Deferred touches match PostgreSQL numeric keys by value, including array elements. For example, a touch for `1.25` follows a version change when `RETURNING` supplies `1.250`. The original SQL arguments keep their scale. [FindMany](AREL.md#finding-several-records-by-key) still treats those as separate requested keys.
- Deferred touches use PostgreSQL equality for `real` and `double precision` keys and their array elements. Distinct NaN bit patterns match the same key, as do positive and negative zero. This lets a [scoped update inside a savepoint](../../recordgen/testdata/association_test.go) advance the deferred version for the right row.
- PostgreSQL compares `interval` keys using 30 days per month and 24 hours per day. A touch for 30 days follows the same row when a savepoint returns one month. This applies to interval arrays too. Database comparisons (formerly `record/touch_key_test.go`) cover negative and extreme values. [Generated Save](../../recordgen/testdata/association_test.go) still writes edits from one month to 30 days because the two can produce different calendar dates.
- Queue touches for persisted rows. For manually constructed stores, supply `WithTouchKey` with the same key representation as `TouchLater`. For older generated stores, raw SQL or separately executed `BuildUpsert` statements, queue the touch after the writes using the new version. Replacing a row behind a queued touch by reusing its key is unsupported.
- Releasing a savepoint transfers pending changes to the parent. Rolling it back restores the parent’s state. The outer transaction writes each pending row once in first registration order, before commit. A stale version or SQL failure aborts the entire transaction. Check the outer error before acting on any result.

See live Rails comparison (formerly `record/touch_later_test.go`), Stockroom subscription rollback (formerly `examples/store/touch_later_test.go`), [SQLite catalog edits](../../examples/sqlite/timestamp_boundary_test.go) and binary composite keys (formerly `record/sqlite/touch_later_test.go`).

## Transaction callbacks

Use the handle supplied to the transaction function for all participating operations. A returned error or panic rolls back the work. A result is available after commit or savepoint release. A released savepoint still depends on its enclosing transaction.

```go
return record.TransactionFunc(ctx, pool, func(tx pgx.Tx) error {
    saved, err := input.Save(ctx, tx, productID)
    if err != nil {
        return err
    }
    return record.AfterCommit(tx, func() { refreshDisplay(saved.ID) })
})
```

- **PostgreSQL** supports `record.Transaction` for a typed result, `record.TransactionFunc` for an error alone and `record.TransactionTx` for explicit pgx options. Start with a pgx pool or idle connection. Nest with `record.Transaction` or `pgx.BeginFunc` on the supplied transaction. Passing an already active raw connection is an error. Pass its transaction handle to nest work.
- **SQLite** uses `sqlite.Transaction(ctx, db, run)` with a pool or a managed transaction. A pool starts a transaction. Passing the callback’s `*sqlite.Tx` starts a savepoint. Use `sqlite.TransactionTx(ctx, pool, opts, run)` for explicit `*sql.TxOptions` at the outer boundary. The supplied `*sqlite.Tx` supports generated reads and writes. Its `QueryRowContext` returns a `sqlite.Row` with `Err` and `Scan`. Both report `sql.ErrTxDone` for a completed scope. The shared `sqlite.DB` interface requires only `QueryContext`. Use `sqlite.TransactionFunc(ctx, db, run)` when the callback returns only an error. A raw `*sql.Tx` cannot join managed work and returns `record.ErrUnmanagedTransaction`. Use `sqlite.AfterCommit` or `sqlite.AfterRollback` to register callbacks. The outer transaction returns its reserved connection before invoking callbacks. [Stockroom](../../examples/sqlite/stock.go) can refresh a display through a pool with a single connection.

For a read-only operation, pass the same reader through every query and
preload. [Stockroom](../../examples/store/readonly_test.go) uses
`pgx.TxOptions{AccessMode: pgx.ReadOnly}` with `record.TransactionTx`.
Nested savepoints inherit that restriction. PostgreSQL still permits
writes to temporary tables. The [SQLite label printer](../../examples/sqlite/sheet_test.go)
opens the existing inventory file with `mode=ro` and keeps its cache on a
separate writable file.

A full record keeps its revision after the read ends. Passing it to
`Save` with a writer can persist edits. For a result that should never
reach `Save`, project into a dedicated type as the
[product index](../../examples/store/inventory/summary.go) does.

A successful savepoint transfers both kinds of callback to its parent in registration order. A rolled-back savepoint runs its rollback callbacks immediately and drops its commit callbacks. The parent can continue. Registration on a finalized handle returns `pgx.ErrTxClosed` or `sql.ErrTxDone`. An unmanaged transaction or opaque wrapper returns `record.ErrUnmanagedTransaction` at registration. Passing a pool registers outside any transaction, so AfterCommit runs immediately and AfterRollback does nothing.

For PostgreSQL tracing, [Stockroom](../../examples/store/observe.go) uses
`pgx.QueryTracer`. A pool decorator can also forward `Begin` or `BeginTx`
and return the original `*pgxpool.Tx`. Register callbacks on the handle
that `record.Transaction` or `record.TransactionTx` passes to your function.
A decorator forwarding that handle's `Begin` preserves the managed savepoint.
Wrapping the returned transaction itself hides its ownership. Registering on
that opaque result or on a native savepoint returns
`record.ErrUnmanagedTransaction`.

If PostgreSQL savepoint release or rollback fails, the immediate managed
parent must roll back. Catching the child error cannot restore permission
to commit. If the parent is itself a savepoint and its rollback succeeds,
the outer transaction can continue. When you supply an unmanaged
`pgx.Tx`, you must roll it back yourself on cleanup failure.

Keep each transaction on one goroutine. Let the helper own its commit, rollback and savepoints. Callbacks run synchronously. Use a fresh handle to query after outer commit. A panic stops the remaining callbacks and propagates to the caller. A committed write survives a callback panic. A failed commit never runs commit callbacks. PostgreSQL can report a definite rollback, for example when a deferred constraint rejects the commit. On SQLite, the tested modernc driver rolls back a failed deferred foreign key commit and exposes extended code 787 via `Code() int`. Grail runs rollback callbacks for this single cause, including a wrapped error. For ambiguous outcomes, including a joined failure or an opaque driver error, Grail drops both callback lists. Do not infer rollback from an error message.

Use callbacks for local effects that can be missed if the process exits. Keep durable [job enqueues](../../examples/store/inventory/restock.go) and [retained broadcasts](../../examples/sqlite/stock.go) inside the transaction.

### Waiting for several commits

Rails finds open transactions through the connection pools in `ActiveRecord.after_all_transactions_commit`. Grail takes the handles involved in this operation explicitly. For a PostgreSQL transaction named `primary` and a SQLite transaction named `local`, register the refresh while both handles are open.

```go
return record.AfterAllTransactionsCommit(refreshDisplay,
    record.Callbacks(primary),
    sqlite.Callbacks(local),
)
```

A call with no transactions or only idle pools runs immediately. An invalid or finalized handle rejects the whole registration. A released savepoint counts when its parent commits. Rolling back any participating scope suppresses the refresh. Finish registration before letting independent connections commit concurrently. The callback runs synchronously on the last committing goroutine.

**Each database commits independently.** [Stockroom’s two-store test](../../examples/sqlite/stock_test.go) commits the second store, then cancels the first. The second edit persists and the combined display stays unchanged. When both commit, the display reads the new counts once. Use this for local coordination only. A process exit or an earlier callback panic can still prevent delivery.

[Two PostgreSQL databases](../../record/pg/multidb_test.go) exercise the nested
multi-database scenario in Rails `transactions_test.rb`. Both the Ruby
and Go checks insert the same key into separate databases and compare
durable rows after all four commit and rollback combinations. Each
database retains exactly its committed writes. The combined notification
fires once when both commit and never after a partial commit. This covers
independent pools and explicit handles. Replica lag, automatic role
selection and distributed atomic commit remain outside the check.

## Database-specific APIs

Grail supports applications that choose their database deliberately. It makes no portability guarantee for application SQL, record shapes or database behavior. Native handles remain available for any operation outside the typed API.

| Decision | PostgreSQL | SQLite |
| --- | --- | --- |
| Inspect | schema.Inspect on pgx under repeatable read | schema/sqlite.Inspect on database/sql or InspectFile via a read-only SQLite connection, one catalog statement |
| Generate | recordgen.PostgreSQL.Source, also the default recordgen.Source | recordgen.SQLite.Source |
| Read rows | pgx field names | Generated destination list and explicit projection |
| Integer storage | int2, int4 and int8 keep their widths | INTEGER uses int64 |
| Text predicates | ILike, Matches and full-text operations | Glob and Like |
| Explicit touch | statement_timestamp() | CURRENT_TIMESTAMP |
| Concurrency | Native row locks and transaction options | Application-configured file transactions and version checks |

Two intermediate representations serve different purposes.

- The catalog describes the database as inspected. Tables preserve keys in declared order, nullability, defaults, generated values and indexes. PostgreSQL keeps domains, enums, arrays and function metadata. SQLite keeps its declared types, CREATE statements, STRICT and WITHOUT ROWID flags. The SQLite inspector splits key terms and partial predicates from the native CREATE INDEX statement. PostgreSQL uses its catalog functions and operator metadata. Both provide conflict targets for code generation.
- Arel represents statements until compilation. Select and Mutation accept BuildFor(arel.SQLite) or BuildFor(arel.PostgreSQL). The compiler applies one dialect to the entire tree, including parameter reuse in subqueries. Existing SQL and Build entry points default to PostgreSQL. Some unsupported constructs, including row locks on SQLite, fail during compilation. Other native SQL errors come from the database.

The generator selects each backend’s type mapping, aggregate results, relation and store. The shared record.StoreFor owns key ordering, field checks, no-op updates and optimistic concurrency. Adapters supply typed handles, row decoding and touch expressions. Generated code never switches databases at runtime.

The [SQLite example](../../examples/sqlite/README.md) is an independent product implementation. It uses the same generation workflow as the PostgreSQL apps. Both engines support migration planning, transactional SQL and snapshots. [SQLite migrations](../../MIGRATIONS.md#sqlite) use native writer locks and explicit rebuild scripts. Both adapters share [association assembly](../../record/preload.go), including key deduplication, inverse attachment and nested loading. Each owns its SQL parameter budget, row decoding and ambiguous link deletion behavior. See the [association guide](AREL.md#association-behavior).

Rails reference points include connection_adapters/sqlite3_adapter.rb, sqlite3/schema_statements.rb, sqlite3/database_statements.rb and the separate Arel visitors for PostgreSQL and SQLite.
