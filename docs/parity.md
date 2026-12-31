# Rails application parity audit

The [release walkthrough](https://github.com/mbriggs/grail/blob/14d659ed/docs/archive/COVERAGE-HISTORY.md#release-walkthrough) uses
generated PostgreSQL and SQLite shops. A developer can edit a versioned
record, recover from conflicts, sign in, reset a password through a queued
message and attach a private file using the public guides. The
[upgrade rehearsal](https://github.com/mbriggs/grail/blob/14d659ed/docs/archive/COVERAGE-HISTORY.md#public-imports) checks existing data,
customized files, captured mail and pending work.

## v0.1 capability map

Classify the behavior a port can use. The detailed comparisons below give
the reference, test and limits for each group. A regression can verify a
trial without making it a supported feature. A review finding inherits
the status of its workflow. Negative findings record the limits of that
status.

### Productized

* [Shop setup and upgrades](#application-startup) cover scaffolding,
  migrations, generation, server and worker startup, development template
  reload and the offline module path.
* [Request handling](#request-to-response) covers resource routes, filters,
  typed HTML, forms and errors, versioned CRUD, sessions, email identity,
  revision-bound reset links and request protection. [Request tests](#application-request-tests)
  use real sessions and isolated databases.
* [Background delivery](#request-tracing-and-shutdown) covers enqueue,
  request correlation, retry and local file delivery. The [portrait](../examples/guides/web/content/portrait.md)
  uses authorized storage and download. Its controller and database
  reference belong to the app.

### Framework-supported

* [Web](../web/README.md) supplies nested routes, staged responses,
  negotiation, flash, validators, layout and capture, helpers, partials,
  template handlers, variants, fragment keys and local asset URLs.
  [Params](../params/README.md) and [model](../model/README.md) support
  permitted fields, typed issues and ordered or grouped responses.
* [Records](../record/README.md), [queries](../arel/README.md),
  [inspection](../schema/README.md), [generation](../recordgen/README.md)
  and [migration](../migrate/README.md) cover the operations and engine
  limits in [durable data](#durable-data-and-input). These include local
  preloads and through reads, scoped and bulk writes, locking, native CTEs,
  windows, large ID sets, transactions, explicit hooks and read-only views.
* [Job](../job/README.md) supports the documented arguments, references,
  deferred enqueue, bulk and batch outcomes, continuations, notifications,
  recovery, scheduling, priorities, concurrency and supervision in
  [the worker comparisons](#failed-job-recovery). [Calendar](../calendar/README.md)
  covers civil arithmetic, zone names, boundaries and queued instants.
  [Signed](../signed/README.md) and [report](../report/README.md)
  cover the stated wire formats, rotation and error reporting.
* [Cache](../cache/README.md), [Cable](../cable/README.md) and
  [Action Cable](../actioncable/README.md) support the documented stores,
  leases, expiry, invalidation, retained streams and socket lifecycle.
  [Replay](https://github.com/mbriggs/grail/blob/14d659ed/docs/archive/COVERAGE-HISTORY.md#message-replay-after-edits) rechecks permissions.
  Revocation can still race the final socket write.
* [Mailer](../mailer/README.md) covers message composition, views,
  preview, SMTP and transactional capture. [Mailbox](../mailbox/README.md)
  covers relay, routing, receipts, retry, bounce and retention.
  [Storage](../storage/README.md) covers disk publication, sweep, PNG and WebP previews,
  direct upload metadata and download. [Rich text](../richtext/README.md)
  covers filtering, [link policies](../richtext/README.md#links) and signed references.

### Application-owned

* [Shop preferences](archive/ACTIVE_RECORD.md#structured-preferences) and
  [state labels](archive/ACTIVE_RECORD.md#integer-and-string-enums) use
  record revisions and predicates. [Domain owners](../recordgen/README.md#read-across-domains-with-a-view)
  maintain cross-package SQL. [Inventory](../examples/sqlite/README.md#signed-warehouse-and-product-selectors)
  owns signed lookup scope, placement drafts and
  [nested edits](../examples/sqlite/README.md#edit-stock-and-warehouse-aisles-together).
* [Stockroom](../examples/store/README.md#try-a-failed-save) owns message
  translations, [subscription tokens](../examples/store/README.md#try-back-in-stock-mail),
  transaction policy, [standby reads](../examples/store/README.md#reading-from-a-standby)
  and [provider integration](../examples/store/README.md#preview-and-delivery).
  [Campfire](../examples/campfire/README.md#try-live-chat) owns membership,
  room policies, routing precedence and editor behavior. See its
  [controller checks](#campfire-session-and-profile-controllers).
* [SQLite backups](../record/sqlite/README.md#back-up-a-live-database)
  are productized through `bin/grail db:backup NEW_FILE`. [Campfire](../examples/campfire/README.md#back-up-and-restore-a-running-installation)
  uses the same command as a generated SQLite shop for Once's `script/admin/prepare-backup`.
  Applications own retention and reconciliation of restored work.
* [Web Push](../webpush/README.md) generates and validates VAPID keys
  and resolves public addresses for application-selected providers.
  [Campfire](../examples/campfire/README.md) combines Once's `generate-secrets`
  and `create-vapid-key` in one command with a push-only option.
  Deployment secret storage remains application-owned.
* Campfire's [preview repair](../examples/campfire/cmd/repair-previews/main.go)
  covers Once's `generate-missing-variants` for recoverable message images.
  Once's `prune-oversized-images` removes old originals from Active Storage.
  Grail stores bounded avatar and logo renditions from the first upload.
  There is no corresponding collection of original portraits to prune.
* Inventory owns [remote publication](../examples/sqlite/README.md#shared-product-photos),
  [multipart archives](../examples/sqlite/README.md#archive-an-inventory-snapshot)
  and [gallery editing](../examples/sqlite/README.md#edit-a-gallery-in-the-browser).
  Recovery tests use controlled endpoints. Production service behavior
  and reusable adapters remain deferred.

### Excluded or deferred

[D53](archive/DECISIONS.md#d53-where-should-sql-failures-become-input-errors)
excludes automatic attribution of arbitrary SQL failures because triggers
can return indistinguishable diagnostics. [D100](archive/DECISIONS.md#d100-where-do-generated-associations-stop)
excludes generated cross-domain navigation to keep dependencies explicit.
[D101](archive/DECISIONS.md#d101-is-windows-a-supported-platform) excludes Windows.
The [follow-up criteria](roadmap.md#after-v01) apply to the remaining
trial-only behaviors and extensions below. In particular the delayed
destruction and encryption trials establish no automatic lifecycle API.

## What was compared

The sibling checkouts were clean. Rails `72fd525d9c01`, Solid Queue
`b9c646a8486e`, Solid Cache `da70ef4f8f9c` and Solid Cable `bba76c2f4377`
match [local references](../internal/testcases/rails.go). Ecto
`fdf5a7cc3aa7` and Ecto SQL `e131b2c3de02` inform the source comparison only.
Campfire `8a58768a38d3` supplies [application scenarios](../examples/campfire/testdata/inventory.rb).
A recorded trace only compares the fields it records. Running the Go
suite does not rerun the upstream Campfire suite. See
[checking concurrent protocols](formal.md) for the order of events across workers.

[The inventory test](../tools/checks/source_test.go) checks direct
production imports. Repeat it from the root with

```sh
go list -f '{{range .Imports}}{{$.ImportPath}} {{.}}{{"\\n"}}{{end}}' ./examples/... | grep ' github.com/mbriggs/grail/internal/' | sort
```

The query currently prints no dependencies. [Stockroom](../examples/store/web/controllers/application_controller.go),
[Campfire](../examples/campfire/web/controllers/messages/messages_controller.go) and the
[generated shop](../cmd/grail/testdata/preview.go) use public rendering
bindings. Tests can still use private verification tools. SQLite inventory
also passes the import check.
Its [stock edits](../examples/sqlite/stock.go) can schedule labels through the public queue. The [tests](../examples/sqlite/queue_test.go) exercise worker shutdown and crash recovery.
`jobrun` belongs behind the worker API. Check direct imports in shipped examples separately
from dependencies of Grail itself.

## Application startup

The [shop walkthrough](../README.md#scaffold-a-web-app) and
[delivery test](../testdb/README.md) share a module path. The
[release rehearsal](../cmd/grail/release_test.go) compiles the guide
in upgraded PostgreSQL and SQLite apps. The [checkout run](https://github.com/mbriggs/grail/blob/14d659ed/docs/archive/COVERAGE-HISTORY.md#product-to-password-reset)
also exercises a locally installed CLI with trimmed source paths.
The [independent shop trials](research/guides.md#independent-shop-trials)
covered both engines using the public guides and generated applications.

Rails loads the application environment for both the server and Solid
Queue's generated `bin/jobs`. Compare railties' `commands/server/server_command.rb`
and Solid Queue's `install/templates/bin/jobs` and `test/unit/cli_test.rb`.
Grail generates [one database setup](../cmd/grail/scaffold/database.tmpl)
in the app. The server owns HTTP configuration and the worker owns mail
delivery. Each command installs its own signal handler and closes its
native pool after draining. This keeps worker startup independent of the
shop's routes and HTTP listener. The [process tests](../cmd/grail/boot_test.go)
exercise both entry points directly. They do not compare Rails process
supervision or preload behavior.

Action View's `railtie.rb` uses the application reloader and a file watcher
when template caching is disabled. Railties' `application/configuration_test.rb`
covers the environment defaults and overrides. In development Grail
[reloads each view set on request](../web/README.md#development-reloads).
Changing a template leaves the worker running. For Go and checked SQL
edits, [the CLI](../cmd/grail/reload.go) builds the server and optional
worker before replacing either process. The [shop edit test](../cmd/grail/edit_loop_test.go)
repairs a template that failed at startup and checks that a later SQL
error leaves the previous binary serving requests.

## Request to response

Like Action Dispatch's `Request#GET`, [controller queries](../web/README.md#controller-actions)
reject bad percent escapes and invalid UTF-8. Grail retains every repeated
value in Go's flat `url.Values` and rejects raw semicolons. Rails took
the last repeated scalar and accepted a literal semicolon in the live check.

| Upstream behavior | Grail evidence | Remaining port work |
| --- | --- | --- |
| Action Dispatch routes and controller preparation | [Resources](../web/routes.go) handle nested and singular paths. [Room guards](../examples/campfire/web/controllers/room_scoped_controller.go) and [preparation tests](https://github.com/mbriggs/grail/blob/14d659ed/docs/archive/COVERAGE-HISTORY.md#routing-and-request-preparation) exercise redirects, halting and method selection. | [Routes.Handler](../web/routes.go) handles crossing patterns in [Campfire](../examples/campfire/web/precedence_test.go). Campfire uses `PrefixedMember` for message permalinks. Grail also accepts an encoded `%40` prefix, which Journey treats as a different literal. A method mismatch returns 405 with Allow. Journey has no matching action. Keep streams and range responses in HTTP handlers. |
| Action Controller implicit render, redirect, conditional GET and flash | [Stockroom](../examples/store/web/controllers/products_controller.go) stages flash before redirect. [Campfire](../examples/campfire/web/controllers/application_controller.go) shares a session filter across login and profile controllers. [Failure after rendering](../examples/campfire/web/profile_staging_test.go) preserves the pending notice and discards staged cookies. [Filter traces](https://github.com/mbriggs/grail/blob/14d659ed/docs/archive/COVERAGE-HISTORY.md#controller-filters) compare the published header with Rails. [Header tests](../web/response_test.go) cover cookies, validators and bodyless statuses. | [Buffered responses](https://github.com/mbriggs/grail/blob/14d659ed/docs/archive/COVERAGE-HISTORY.md#controller-dispatch) protect middleware headers on failed renders. [Campfire message history](../examples/campfire/web/controllers/messages/messages_controller.go) uses `ServePrivate` to hash the rendered bytes for a strong ETag. [Catalog responses](https://github.com/mbriggs/grail/blob/14d659ed/docs/archive/COVERAGE-HISTORY.md#conditional-catalog-responses) compare [strict freshness](https://github.com/rails/rails/blob/72fd525d9c012ecfe8177eeeb7988000a7cd873b/actionpack/lib/action_dispatch/http/cache.rb) with [Action Controller tests](https://github.com/rails/rails/blob/72fd525d9c012ecfe8177eeeb7988000a7cd873b/actionpack/test/controller/api/conditional_get_test.rb). Public responses require revalidation. Applications own expiry policy. Direct HTTP handlers own the point at which they commit the response. |
| Action View resolver, capture, partials, helpers and cache digest | Rails' `template/resolver.rb` separates locale, format, variant and handler. [Typed entries](archive/view-study.md#fresh-scaffold-helper-trial) use explicit paths. [Stockroom](archive/view-study.md#stockroom-field-rendering) shares fields across products and subscriptions. [Campfire's layouts](archive/view-study.md#campfire-document-head) bind the head and asset tags in the same snapshot as [search and message cards](archive/view-study.md#campfire-search-and-single-messages). | D48 selects format and handler separately. [Regional and variant lookup](../web/README.md#localized-pages) use an application filesystem. [Custom handlers](https://github.com/mbriggs/grail/blob/14d659ed/docs/archive/COVERAGE-HISTORY.md#template-handlers) translate trusted source per view set. IDE rename support remains open. The [complete shop comparison](archive/view-study.md#generated-typed-pages) covers forms and layouts. |
| Strong parameters, Active Model errors and form helpers | [Static selections](../params/README.md) and [RecordForm](../web/record_form.go) share fields. The application owns the [shared validation response](../model/README.md#shared-responses), [tested in both shops](https://github.com/mbriggs/grail/blob/14d659ed/docs/archive/COVERAGE-HISTORY.md#validation-messages). [Versioned partial edits](../examples/store/web/controllers/product_updates_controller.go) preserve omitted values. [Localized errors](https://github.com/mbriggs/grail/blob/14d659ed/docs/archive/COVERAGE-HISTORY.md#regional-editor) retain codes through redisplay. [Multipart controls](https://github.com/mbriggs/grail/blob/14d659ed/docs/archive/COVERAGE-HISTORY.md#multipart-controls) and [radio groups](https://github.com/mbriggs/grail/blob/14d659ed/docs/archive/COVERAGE-HISTORY.md#radio-groups) exercise real browsers. | [Member lists](https://github.com/mbriggs/grail/blob/14d659ed/docs/archive/COVERAGE-HISTORY.md#room-selections) require a selection. [Indexed aisle edits](https://github.com/mbriggs/grail/blob/14d659ed/docs/archive/COVERAGE-HISTORY.md#nested-writes) accept sparse client-added placements within an authorized catalog. [Pack sizes](https://github.com/mbriggs/grail/blob/14d659ed/docs/archive/COVERAGE-HISTORY.md#nested-pack-creation) allow new rows without preassigned slots and preserve omitted children. All three reject file collisions. [Barcodes within packs](https://github.com/mbriggs/grail/blob/14d659ed/docs/archive/COVERAGE-HISTORY.md#barcodes-within-packs) exercise two levels through Rack and Active Record. The shop owns [indexed field grouping](https://github.com/mbriggs/grail/blob/14d659ed/docs/archive/COVERAGE-HISTORY.md#indexed-field-grouping) and the transaction. [Singular photo edits](https://github.com/mbriggs/grail/blob/14d659ed/docs/archive/COVERAGE-HISTORY.md#singular-photo-edits) follow `update_only` with signed replacement checks. Both editors keep ownership and persistence in application code. Never let hidden checkbox defaults weaken ordinary scalar rejection. Keep passwords out of redisplay. |
| Rails authentication generator, sessions and request protection | [Generated shops](https://github.com/mbriggs/grail/blob/14d659ed/docs/archive/COVERAGE-HISTORY.md#editable-session-handlers) use session-bound forms, local returns and server revocation. [Campfire reset](../examples/campfire/web/passwords_test.go) checks mailed links and session rotation. | [Generated resets](https://github.com/mbriggs/grail/blob/14d659ed/docs/archive/COVERAGE-HISTORY.md#password-reset-mail) cover both engines with local delivery. Production transport belongs to the app. [D55](archive/DECISIONS.md#d55-what-should-installing-authentication-do-to-existing-routes) sets the inherited sign-in default. [D56](archive/DECISIONS.md#d56-how-should-routes-and-controller-filters-compose) uses [controller filters](https://github.com/mbriggs/grail/blob/14d659ed/docs/archive/COVERAGE-HISTORY.md#controller-filters) for exceptions. Direct HTTP handlers retain their own policy. |

Stockroom's typed scaffold overlay used 149 application lines against
162 for an extended standard template and 185 for a hybrid. It kept
ordinary HTTP handlers. [Campfire's room conversion](archive/view-study.md#room-and-editor-sections)
increased Go code. Neither result establishes the cost of a complete
public dispatch and view stack. Keep the public controller decision
independent of the renderer's measured value.

## Durable data and input

* **Domain packages.** [D100](archive/DECISIONS.md#d100-where-do-generated-associations-stop)
  settles ownership. Public typed queries support [explicit roster reads](https://github.com/mbriggs/grail/blob/14d659ed/docs/archive/COVERAGE-HISTORY.md#rosters-during-deletion)
  and [collated joins](https://github.com/mbriggs/grail/blob/14d659ed/docs/archive/COVERAGE-HISTORY.md#collated-channel-keys). Applications
  own [view definitions and refresh](../recordgen/README.md#read-across-domains-with-a-view).
  Both engines support generated read-only view queries. The
  [connected shop](https://github.com/mbriggs/grail/blob/14d659ed/docs/archive/COVERAGE-HISTORY.md#order-views-across-domains) verifies
  composite keys, rollback and query counts across three packages.

* **Structured preferences.** Rails [compares individual keys](https://github.com/rails/rails/blob/72fd525d9c012ecfe8177eeeb7988000a7cd873b/activerecord/lib/active_record/store.rb#L153-L207)
  and [leaves a NULL document untouched on read](https://github.com/rails/rails/blob/72fd525d9c012ecfe8177eeeb7988000a7cd873b/activerecord/test/cases/store_test.rb#L197-L231).
  [Shop methods](archive/ACTIVE_RECORD.md#structured-preferences) decode a draft
  and compare it with the original before encoding, following the
  [Ecto reversion rule](https://github.com/elixir-ecto/ecto/blob/fdf5a7cc3aa72bc67a68aea75268a028ca0eaba3/lib/ecto/changeset.ex#L1953-L1977).
  The [two-engine comparison](https://github.com/mbriggs/grail/blob/14d659ed/docs/archive/COVERAGE-HISTORY.md#order-preferences) uses
  application-owned boolean accessors, public record revisions and
  whole-row optimistic locking. The application rejects non-boolean
  values for these keys. Rails allows other JSON types.
* **Integer and string enums.** Rails [maps stored codes to labels](https://github.com/rails/rails/blob/72fd525d9c012ecfe8177eeeb7988000a7cd873b/activerecord/lib/active_record/enum.rb#L212-L238)
  and its [negative scopes include NULL](https://github.com/rails/rails/blob/72fd525d9c012ecfe8177eeeb7988000a7cd873b/activerecord/test/cases/enum_test.rb#L87-L97).
  An unknown code reads as nil in Rails. [Ecto.Enum](https://github.com/elixir-ecto/ecto/blob/fdf5a7cc3aa72bc67a68aea75268a028ca0eaba3/lib/ecto/enum.ex#L180-L197)
  rejects it on load. Grail exposes the stored value so a reader can
  distinguish an unknown code from SQL NULL. [Generated shops](https://github.com/mbriggs/grail/blob/14d659ed/docs/archive/COVERAGE-HISTORY.md#order-states)
  use application-owned labels and public typed predicates. The
  [porting guide](archive/ACTIVE_RECORD.md#integer-and-string-enums) shows
  both negative filters.
* **Email identity.** The [Rails authentication model](https://github.com/rails/rails/blob/72fd525d9c012ecfe8177eeeb7988000a7cd873b/railties/lib/rails/generators/rails/authentication/templates/app/models/user.rb.tt)
  declares a normalizer. [Active Model](https://github.com/rails/rails/blob/72fd525d9c012ecfe8177eeeb7988000a7cd873b/activemodel/lib/active_model/attributes/normalization.rb#L50-L72)
  applies it to assignment and typed query arguments. Grail keeps the rule
  in the editable [authentication scaffold](https://github.com/mbriggs/grail/blob/14d659ed/docs/archive/COVERAGE-HISTORY.md#email-normalization).
  Callers pass the normalized value to `Set` and `Eq`. This keeps record
  loading faithful to the database and leaves other email columns alone.
* **Opaque subscription tokens.** Rails [has_secure_token](https://github.com/rails/rails/blob/72fd525d9c012ecfe8177eeeb7988000a7cd873b/activerecord/lib/active_record/secure_token.rb)
  can issue a token before SQL. The [upstream tests](https://github.com/rails/rails/blob/72fd525d9c012ecfe8177eeeb7988000a7cd873b/activerecord/test/cases/secure_token_test.rb)
  cover supplied values and regeneration. [Stockroom](https://github.com/mbriggs/grail/blob/14d659ed/docs/archive/COVERAGE-HISTORY.md#subscription-token-rotation)
  uses PostgreSQL UUIDs at insert and on explicit reset. The unique
  index covers all writers. Rails initialization, Base58 length and
  prefix options remain application choices. Both the browser and mail
  handler use the token as the deletion predicate.
* **Revision-bound tokens.** Active Record [includes the declared lifetime
  in the purpose](https://github.com/rails/rails/blob/72fd525d9c012ecfe8177eeeb7988000a7cd873b/activerecord/lib/active_record/token_for.rb#L14-L37)
  and [rechecks embedded data after lookup](https://github.com/rails/rails/blob/72fd525d9c012ecfe8177eeeb7988000a7cd873b/activerecord/test/cases/token_for_test.rb#L64-L116).
  [Generated resets](https://github.com/mbriggs/grail/blob/14d659ed/docs/archive/COVERAGE-HISTORY.md#reset-link-revisions) compare a
  custom Rails definition for the same account fields. Rails
  [has_secure_password](https://github.com/rails/rails/blob/72fd525d9c012ecfe8177eeeb7988000a7cd873b/activemodel/lib/active_model/secure_password.rb#L266-L268)
  uses part of the salt. Grail includes the email address and full digest
  and encrypts the payload. The comparison checks acceptance across
  changes. It does not assume interchangeable tokens.
* **Signed record IDs.** [Active Record](https://github.com/rails/rails/blob/72fd525d9c012ecfe8177eeeb7988000a7cd873b/activerecord/lib/active_record/signed_id.rb)
  checks the model purpose before searching a relation. Its
  [signed ID tests](https://github.com/rails/rails/blob/72fd525d9c012ecfe8177eeeb7988000a7cd873b/activerecord/test/cases/signed_id_test.rb)
  cover composite keys and rotation. [Inventory](https://github.com/mbriggs/grail/blob/14d659ed/docs/archive/COVERAGE-HISTORY.md#signed-placement-selectors)
  uses explicit Rails model names, validates key shape and reports rotation
  only on successful lookup. Applications own identity policy and scope.
  Edited records use their originally loaded keys. No generated method
  needs to infer a Ruby namespace, serializer or tenant policy.
* **Scoped creation.** Rails [computes defaults](https://github.com/rails/rails/blob/72fd525d9c012ecfe8177eeeb7988000a7cd873b/activerecord/lib/active_record/relation.rb#L1293)
  before assigning explicit draft attributes, while [bulk inserts](https://github.com/rails/rails/blob/72fd525d9c012ecfe8177eeeb7988000a7cd873b/activerecord/lib/active_record/insert_all.rb)
  merge the scope last. [Grail's comparisons](https://github.com/mbriggs/grail/blob/14d659ed/docs/archive/COVERAGE-HISTORY.md#scoped-creation)
  distinguish exact lookup keys, direct child writes and bulk defaults.
  Grail drafts start at the generated table. The application assigns values
  that come from a query, keeping SQL expressions out of draft fields.
  [Warehouse placements](https://github.com/mbriggs/grail/blob/14d659ed/docs/archive/COVERAGE-HISTORY.md#warehouse-placement-drafts)
  follow [find_or_initialize_by](https://github.com/rails/rails/blob/72fd525d9c012ecfe8177eeeb7988000a7cd873b/activerecord/lib/active_record/relation.rb#L317-L319)
  and its [composite association test](https://github.com/rails/rails/blob/72fd525d9c012ecfe8177eeeb7988000a7cd873b/activerecord/test/cases/relations_test.rb#L1819-L1849).
  Keep Take and New separate. The extra assignments are visible, only a
  miss constructs a draft and neither the generator nor the relation
  needs a second mapping from column names to Go setters.

* **CTEs and windows.** Put recursive reads, materialization hints, window
  frames and ranking functions in `queries.sql`. The [review report](../examples/guides/web/content/review-report.md)
  uses a generated query for `dense_rank()` on both engines. PostgreSQL
  supports writes inside a CTE. SQLite requires separate statements.

* **Large ID lists.** Rails [recompiles without prepared statements](https://github.com/rails/rails/blob/72fd525d9c012ecfe8177eeeb7988000a7cd873b/activerecord/lib/active_record/connection_adapters/abstract/database_statements.rb#L42-L46)
  past the [bind limit](https://github.com/rails/rails/blob/72fd525d9c012ecfe8177eeeb7988000a7cd873b/activerecord/test/cases/bind_parameter_test.rb).
  [Ecto SQL](https://github.com/elixir-ecto/ecto_sql/blob/e131b2c3de02a0438fca54b249304e4b175e5fa8/lib/ecto/adapters/postgres/connection.ex#L950-L969)
  uses one array for interpolated lists. Grail makes that choice
  [explicit](archive/AREL.md#large-postgresql-id-lists). [Campfire](https://github.com/mbriggs/grail/blob/14d659ed/docs/archive/COVERAGE-HISTORY.md#large-room-memberships)
  rejects a missing member like Rails’ [ID writer](https://github.com/rails/rails/blob/72fd525d9c012ecfe8177eeeb7988000a7cd873b/activerecord/lib/active_record/associations/collection_association.rb#L65-L81).
  Its unique membership pairs collapse repeated IDs. Rails also supports
  [through associations with duplicates](https://github.com/rails/rails/blob/72fd525d9c012ecfe8177eeeb7988000a7cd873b/activerecord/test/cases/associations/has_many_through_associations_test.rb#L755-L763).
* **Row locks.** Active Record accepts a [custom clause](https://github.com/rails/rails/blob/72fd525d9c012ecfe8177eeeb7988000a7cd873b/activerecord/lib/arel/select_manager.rb)
  and tests [wait policies](https://github.com/rails/rails/blob/72fd525d9c012ecfe8177eeeb7988000a7cd873b/activerecord/test/cases/locking_test.rb).
  [Targeted locks](https://github.com/mbriggs/grail/blob/14d659ed/docs/archive/COVERAGE-HISTORY.md#targeted-row-locks) match which rows
  another PostgreSQL session can acquire on either side of a self-join.
  Grail quotes each target and exposes one strength and wait policy per
  SELECT. Mixed strengths still require native SQL. SQLite rejects locks.
* **Queries and associations.** [The record inventory](record.md#what-belongs-where)
  maps Rails query entry points to typed primitives, compositions and
  native SQL. Rails' preloader groups compatible branches. Grail verifies
  [inverse identity and query counts](archive/ACTIVE_RECORD.md#behavior-and-evidence)
  and [filtered pages](../record/pg/association_join_rails_test.go). Mixed
  targets and [three-hop reads](../record/pg/through_test.go) have explicit
  solutions. Rails [assembles through records](https://github.com/rails/rails/blob/72fd525d9c012ecfe8177eeeb7988000a7cd873b/activerecord/lib/active_record/associations/preloader/through_association.rb)
  from the loaded links and [tests composite constraints](https://github.com/rails/rails/blob/72fd525d9c012ecfe8177eeeb7988000a7cd873b/activerecord/test/cases/associations/eager_test.rb#L2054-L2069).
  [Roster deletion](https://github.com/mbriggs/grail/blob/14d659ed/docs/archive/COVERAGE-HISTORY.md#rosters-during-deletion) matches the
  three reads and missing-user behavior on both engines. Traversal is
  generated within a package and explicit across packages.
  [Channel lookup](https://github.com/mbriggs/grail/blob/14d659ed/docs/archive/COVERAGE-HISTORY.md#collated-channel-keys) follows the
  database equality used by [Rails citext queries](https://github.com/rails/rails/blob/72fd525d9c012ecfe8177eeeb7988000a7cd873b/activerecord/test/cases/adapters/postgresql/citext_test.rb#L68-L72).
  The pinned [Rails preloader](https://github.com/rails/rails/blob/72fd525d9c012ecfe8177eeeb7988000a7cd873b/activerecord/lib/active_record/associations/preloader/association.rb#L184-L195)
  groups by Ruby keys and loses case variants that its join resolves.
  [Singular through reads](https://github.com/mbriggs/grail/blob/14d659ed/docs/archive/COVERAGE-HISTORY.md#singular-through-reads)
  match [Rails scoped preloads](https://github.com/rails/rails/blob/72fd525d9c012ecfe8177eeeb7988000a7cd873b/activerecord/test/cases/associations/has_one_through_associations_test.rb#L169-L196).
  Rails can [replace the intermediate row](https://github.com/rails/rails/blob/72fd525d9c012ecfe8177eeeb7988000a7cd873b/activerecord/lib/active_record/associations/has_one_through_association.rb).
  [D87](archive/DECISIONS.md#d87-when-does-a-through-path-load-a-pointer)
  keeps that write explicit.
  [Shared parents](https://github.com/mbriggs/grail/blob/14d659ed/docs/archive/COVERAGE-HISTORY.md#through-a-shared-parent) cover
  [singular preloading](https://github.com/rails/rails/blob/72fd525d9c012ecfe8177eeeb7988000a7cd873b/activerecord/test/cases/associations/has_one_through_associations_test.rb#L290-L302)
  and [collections after a key change](https://github.com/rails/rails/blob/72fd525d9c012ecfe8177eeeb7988000a7cd873b/activerecord/test/cases/associations/has_many_through_associations_test.rb#L1366-L1387).
  Rails [tracks the foreign key](https://github.com/rails/rails/blob/72fd525d9c012ecfe8177eeeb7988000a7cd873b/activerecord/lib/active_record/associations/through_association.rb#L92-L116)
  for lazy refresh. Grail reads the current key on explicit lookup or preload.
  [Session lookup](https://github.com/mbriggs/grail/blob/14d659ed/docs/archive/COVERAGE-HISTORY.md#sessions-across-tabs)
  joins one owner without a second snapshot. [Room preferences](https://github.com/mbriggs/grail/blob/14d659ed/docs/archive/COVERAGE-HISTORY.md#room-selections)
  use an existing typed projection because the form needs three fields.
  Neither workflow requires a new API for tracked joins. A filtered
  parent page and the children subsequently loaded are distinct contracts.
* **Writes.** [Nested histories](../record/pg/nested_history_test.go),
  [dependent destruction](../record/pg/dependent_test.go) and [counter histories](../record/pg/counter_history_test.go)
  show how explicit transactions can replace selected autosave, destruction
  and counter callbacks. Callers still own ordering and coverage of all
  writers, including bulk and native statements. Compare aborts, stale
  deletes, inverse changes and after-commit effects before extracting more
  lifecycle machinery.
  Rails [captures IDs](https://github.com/rails/rails/blob/72fd525d9c012ecfe8177eeeb7988000a7cd873b/activerecord/lib/active_record/associations/has_many_association.rb)
  and [checks the owner](https://github.com/rails/rails/blob/72fd525d9c012ecfe8177eeeb7988000a7cd873b/activerecord/lib/active_record/destroy_association_async_job.rb)
  before destroying those IDs. The [dual-engine trial](https://github.com/mbriggs/grail/blob/14d659ed/docs/archive/COVERAGE-HISTORY.md#delayed-dependent-destruction)
  also checks each child's current owner. Rails' [broader cases](https://github.com/rails/rails/blob/72fd525d9c012ecfe8177eeeb7988000a7cd873b/activerecord/test/activejob/destroy_association_async_test.rb)
  include composite and through keys. The [shared tag trial](https://github.com/mbriggs/grail/blob/14d659ed/docs/archive/COVERAGE-HISTORY.md#delayed-through-deletion)
  compares the Rails target deletion policy with orphan-only cleanup
  and checks tenant isolation. The [story trial](https://github.com/mbriggs/grail/blob/14d659ed/docs/archive/COVERAGE-HISTORY.md#delayed-singular-deletion)
  compares [has_one](https://github.com/rails/rails/blob/72fd525d9c012ecfe8177eeeb7988000a7cd873b/activerecord/lib/active_record/associations/has_one_association.rb)
  and [polymorphic belongs_to](https://github.com/rails/rails/blob/72fd525d9c012ecfe8177eeeb7988000a7cd873b/activerecord/lib/active_record/associations/belongs_to_association.rb)
  with explicit queue handlers. Rails deletes captured targets after
  reassignment. The trial preserves a moved cover or claimed writer.
  [Replacement and retry](https://github.com/mbriggs/grail/blob/14d659ed/docs/archive/COVERAGE-HISTORY.md#delayed-singular-deletion)
  use immutable target keys and serialize owner recreation with cleanup.
  Rails rechecks the owner once and deletes by captured application ID.
  The Go trial assumes all PostgreSQL creators take the same lock.
* **Attribution.** Rails' uniqueness validator can race a concurrent write.
  Ecto SQL's PostgreSQL adapter extracts constraint names and Ecto Repo
  matches declared constraints. No tested class passed [D53](https://github.com/mbriggs/grail/blob/14d659ed/docs/archive/COVERAGE-HISTORY.md#sql-failure-attribution). [PostgreSQL rewrites](archive/PERSISTENCE.md#constraint-attribution-costs)
  and [SQLite audit triggers](../examples/sqlite/constraint_test.go)
  defeat matching by diagnostics alone. Keep native failures on ambiguous
  writes. No new changeset or SQL catalog query per save is justified.
* **Schema and operations.** [SQL migrations](../MIGRATIONS.md#verification-map)
  and pinned projections support rolling schema changes. [Multiple databases](../record/pg/multidb_test.go)
  have independent commits. [Stockroom and SQLite inventory](https://github.com/mbriggs/grail/blob/14d659ed/docs/archive/COVERAGE-HISTORY.md#replica-lag-and-rollback)
  reject edits from a lagging standby or stale file copy on the writer.
  [Encrypted cutover](../record/pg/encrypted_cutover_test.go)
  checks an offline migration. These do not supply automatic replica
  routing, distributed commit or transparent online re-encryption.
* **Scaling.** The [100-table comparison](archive/record.md#package-boundary-trial)
  reduced first build from 30.70 to 10.93 seconds, one domain edit from
  30.46 to 4.43 seconds and peak memory from 14.84 to 9.31 GB. Total
  archives grew. All associations stayed within groups. Splitting connected
  Campfire models slowed the first build and saved only 1.06 seconds on
  the domain edit. A [three-table cycle](archive/record.md#connected-package-comparison)
  saved time on user edits but required explicit tenant scoping. In
  the [connected 100-table trial](archive/record.md#connected-roster-at-scale)
  a users-only edit reused nine packages and cut edit-to-test time
  about sixfold on both engines. The batched roster kept three queries
  at the cost of an explicit composite-key lookup in application code.
  [Full application builds](research/builds.md)
  separate compiler peaks from the memory of all concurrent processes.

## Work outside the request

| Reference | What a port can rely on | What remains |
| --- | --- | --- |
| Active Job and Solid Queue | [PostgreSQL jobs](../job/README.md) have durable claims, retries, concurrency limits, continuations, batches and scheduling. [Recovery](https://github.com/mbriggs/grail/blob/14d659ed/docs/archive/COVERAGE-HISTORY.md#job-savepoint-failures) includes lost replies. [Worker loss](https://github.com/mbriggs/grail/blob/14d659ed/docs/archive/COVERAGE-HISTORY.md#worker-loss-and-administration) leaves claims eligible for lease recovery where Solid Queue parks them on pruning. | [SQLite jobs](../examples/sqlite/README.md#queue-a-label-after-a-stock-edit) claim one eligible ID per writer turn. SQLite supports [shared limits](https://github.com/mbriggs/grail/blob/14d659ed/docs/archive/COVERAGE-HISTORY.md#sqlite-concurrency-limits). Both engines support [job batches](https://github.com/mbriggs/grail/blob/14d659ed/docs/archive/COVERAGE-HISTORY.md#sqlite-job-batches). |
| Active Support fetch write options | [Single-key generation](https://github.com/rails/rails/blob/72fd525d9c01/activesupport/lib/active_support/cache.rb#L1139-L1191) and [the dynamic options test](https://github.com/rails/rails/blob/72fd525d9c01/activesupport/test/cache/behaviors/cache_store_behavior.rb#L47-L71) allow a block to replace expiry and version. | [FetchWith](../cache/README.md#expiry-discovered-during-a-fetch) applies to byte and typed database stores. [Both engines](https://github.com/mbriggs/grail/blob/14d659ed/docs/archive/COVERAGE-HISTORY.md#loader-selected-expiry) preserve the absolute instant through a delayed write. [D93](archive/DECISIONS.md#d93-when-can-a-loader-change-cache-expiry-and-version) covers elapsed deadlines. |
| Memory cache invalidation | [Rails MemoryStore](https://github.com/rails/rails/blob/72fd525d9c01/activesupport/lib/active_support/cache/memory_store.rb#L184-L194) matches a snapshot of keys. [Solid Cache](https://github.com/rails/solid_cache/blob/da70ef4f8f9c/test/unit/delete_matched_test.rb) explicitly rejects pattern deletion. | [Memory.DeleteMatched](../cache/README.md#memory) takes a Go predicate. [Live comparisons and a concurrent replacement](https://github.com/mbriggs/grail/blob/14d659ed/docs/archive/COVERAGE-HISTORY.md#memory-cache-invalidation) cover matching and the stronger replacement guarantee. Database stores retain explicit key deletion. |
| Solid Cache | [FetchMulti and failure policy](../cache/README.md#when-the-database-is-unavailable) distinguish missing values, read failure and uncertain publication. Solid Cache rescues selected transient database exceptions. | [Concurrent misses](../examples/sqlite/labels_test.go) and [100 copies](../examples/sqlite/sheet_test.go) bound fallback per sheet. Independent requests can each wait on the writer. [Solid Cache expiry](https://github.com/rails/solid_cache/blob/da70ef4f8f9c5ad6490b3994cd4d67dcf5e3659a/app/models/solid_cache/entry/expiration.rb) samples from an ID prefix. Grail keeps FIFO among eligible entries so an old key beyond that prefix can still expire in [one sweep](https://github.com/mbriggs/grail/blob/14d659ed/docs/archive/COVERAGE-HISTORY.md#cache-expiration-and-listener-probes). [Bounded maintenance](https://github.com/mbriggs/grail/blob/14d659ed/docs/archive/COVERAGE-HISTORY.md#cache-maintenance-under-load) matches Solid Cache’s expiry volume for equal write bursts. [D75](archive/DECISIONS.md#d75-who-schedules-cache-expiry) uses a caller-owned timer and explicit retries. [Exact capacity checks](https://github.com/mbriggs/grail/blob/14d659ed/docs/archive/COVERAGE-HISTORY.md#exact-capacity-under-writes) preserve the newest suffix and skip running totals on idle caches. They still scan the namespace. A failed counter operation cannot silently become zero. |
| Solid Cable and Action Cable | [Origin and reconnect tests](https://github.com/mbriggs/grail/blob/14d659ed/docs/archive/COVERAGE-HISTORY.md#action-cable-origins) compare the [Rails policy](https://github.com/rails/rails/blob/72fd525d9c012ecfe8177eeeb7988000a7cd873b/actioncable/lib/action_cable/server/base.rb#L154-L166) and Rails browser client. [Shared identifiers](https://github.com/mbriggs/grail/blob/14d659ed/docs/archive/COVERAGE-HISTORY.md#shared-action-cable-identifiers) match the [Rails client](https://github.com/rails/rails/blob/72fd525d9c012ecfe8177eeeb7988000a7cd873b/actioncable/app/javascript/action_cable/subscriptions.js#L29-L75) and [double subscribe test](https://github.com/rails/rails/blob/72fd525d9c012ecfe8177eeeb7988000a7cd873b/actioncable/test/connection/subscriptions_test.rb#L99-L109) on the wire. [Ordered action replies](https://github.com/mbriggs/grail/blob/14d659ed/docs/archive/COVERAGE-HISTORY.md#ordered-action-replies) match Rails on successful commands. [Live stream changes](https://github.com/mbriggs/grail/blob/14d659ed/docs/archive/COVERAGE-HISTORY.md#switching-live-sources) match Rails forwarding after registration on both engines. [Pausing a channel](https://github.com/mbriggs/grail/blob/14d659ed/docs/archive/COVERAGE-HISTORY.md#pausing-a-channel) stops its sources and preserves its actions. [Replacement checks](formal.md#faults-to-plant-again) cover late payloads and denials during cleanup. [Two rooms and retained replay](https://github.com/mbriggs/grail/blob/14d659ed/docs/archive/COVERAGE-HISTORY.md#application-cable) exercise the Rails client, isolation after revocation, reconnect and a trim gap on both log engines. | [Solid Cable](https://github.com/mbriggs/grail/blob/14d659ed/docs/archive/COVERAGE-HISTORY.md#solid-cable-drain) agrees on accepted batches, shutdown and lagging readers. [Rails streams](https://github.com/rails/rails/blob/72fd525d9c012ecfe8177eeeb7988000a7cd873b/actioncable/lib/action_cable/channel/streams.rb#L171-L206) forward decoded broadcasts by default. [Campfire](https://github.com/mbriggs/grail/blob/14d659ed/docs/archive/COVERAGE-HISTORY.md#revocation-during-a-broadcast) rechecks every visit after rendering, even if the roster notification was lost. [Slow readers](https://github.com/mbriggs/grail/blob/14d659ed/docs/archive/COVERAGE-HISTORY.md#slow-socket-delivery) exercise replay and duplicate suppression. [Rails buffers writes](https://github.com/rails/rails/blob/72fd525d9c012ecfe8177eeeb7988000a7cd873b/actioncable/lib/action_cable/server/socket/stream.rb#L36-L91). Grail waits before the producer authorizes another delivery. A retained position alone cannot restore browser state. [D71](archive/DECISIONS.md#d71-how-do-browser-and-native-sockets-authenticate) requires explicit native authentication and ignores unverified forwarded hosts. |
| Local delivery | [Rails registers file delivery](https://github.com/rails/rails/blob/72fd525d9c01/actionmailer/lib/action_mailer/delivery_methods.rb#L30-L37) and [tests the default directory](https://github.com/rails/rails/blob/72fd525d9c01/actionmailer/test/delivery_methods_test.rb#L36-L39). Ruby Mail appends by envelope recipient. | [Generated workers](https://github.com/mbriggs/grail/blob/14d659ed/docs/archive/COVERAGE-HISTORY.md#local-file-delivery) use [FileDelivery](../mailer/README.md#local-file-delivery) with one replaceable file per ID for retries. [D94](archive/DECISIONS.md#d94-how-should-a-worker-deliver-mail-to-local-files) describes the privacy and filesystem tradeoffs. |
| Action Mailer | [Message](../mailer/README.md) supports [transactional capture](archive/DECISIONS.md#d95-who-owns-local-sqlite-mail-capture), MIME delivery and [inline images](../mailer/README.md#inline-images) using the same grouping as Action Mailer. [Browser previews](https://github.com/mbriggs/grail/blob/14d659ed/docs/archive/COVERAGE-HISTORY.md#inline-mail-previews) compare [Rails CID replacement](https://github.com/rails/rails/blob/72fd525d9c012ecfe8177eeeb7988000a7cd873b/actionmailer/lib/action_mailer/inline_preview_interceptor.rb) and the [multipart preview fixture](https://github.com/rails/rails/blob/72fd525d9c012ecfe8177eeeb7988000a7cd873b/railties/test/application/mailer_previews_test.rb#L823-L869). A [preview catalog](../mailer/README.md#browser-previews) lists synthetic messages and reloads on refresh. The [shop exercise](../examples/guides/web/content/password-reset.md#preview) compares HTML, text and encoded headers. Previews omit the SMTP envelope, blind recipients and attachment downloads. [Stockroom workers](../examples/store/README.md#preview-and-delivery) select local capture or HTTPS delivery and accept replies at the sender domain. | [Shared replies](https://github.com/mbriggs/grail/blob/14d659ed/docs/archive/COVERAGE-HISTORY.md#shared-ticket-replies) compare the [Rails address lists](https://github.com/rails/rails/blob/72fd525d9c012ecfe8177eeeb7988000a7cd873b/actionmailer/lib/action_mailer/base.rb#L804-L810) and [Cc and Bcc tests](https://github.com/rails/rails/blob/72fd525d9c012ecfe8177eeeb7988000a7cd873b/actionmailer/test/base_test.rb#L78-L90). Only the envelope carries blind copies on delivery. [SMTP acceptance](https://github.com/mbriggs/grail/blob/14d659ed/docs/archive/COVERAGE-HISTORY.md#smtp-acceptance) compares the [default Rails adapter](https://github.com/rails/rails/blob/72fd525d9c012ecfe8177eeeb7988000a7cd873b/actionmailer/lib/action_mailer/delivery_methods.rb#L20-L29) and [settings tests](https://github.com/rails/rails/blob/72fd525d9c012ecfe8177eeeb7988000a7cd873b/actionmailer/test/delivery_methods_test.rb#L25-L34). Grail separates submission from QUIT. [Threaded replies](https://github.com/mbriggs/grail/blob/14d659ed/docs/archive/COVERAGE-HISTORY.md#threaded-replies) match [Action Mailer headers](https://github.com/rails/rails/blob/72fd525d9c012ecfe8177eeeb7988000a7cd873b/actionmailer/lib/action_mailer/base.rb#L704-L735) and [reply tests](https://github.com/rails/rails/blob/72fd525d9c012ecfe8177eeeb7988000a7cd873b/actionmailer/test/base_test.rb#L138-L152) for supported IDs. The application chooses recipients. [A filename selects one format](../mailer/README.md#single-format-templates). An action name requires both. Rails [discovers available templates](https://github.com/rails/rails/blob/72fd525d9c012ecfe8177eeeb7988000a7cd873b/actionmailer/lib/action_mailer/base.rb#L1012-L1026). [MIME comparisons](https://github.com/mbriggs/grail/blob/14d659ed/docs/archive/COVERAGE-HISTORY.md#single-format-mail) cover both modes. A provider can accept a send before acknowledgement is lost. Stable IDs help deduplication but cannot guarantee exactly-once delivery. |
| Action Mailbox | Rails stores source via Active Storage and schedules after commit. The [public relay](../mailbox/README.md) commits source and job together on PostgreSQL and [SQLite](https://github.com/mbriggs/grail/blob/14d659ed/docs/archive/COVERAGE-HISTORY.md#sqlite-inbound-mail). SQLite serializes cleanup and redelivery through its writer. [Stockroom](../examples/store/replies_test.go) consumes token-authorized replies. | [Opt-in cleanup](../examples/store/README.md#inbound-retention) uses an elapsed interval and bounded pages. [Cursor sweeps](https://github.com/mbriggs/grail/blob/14d659ed/docs/archive/COVERAGE-HISTORY.md#locked-receipt-backlogs) skip locked receipts and revisit them on the next pass. [Ticket attachments](https://github.com/mbriggs/grail/blob/14d659ed/docs/archive/COVERAGE-HISTORY.md#ticket-attachments) use application-owned MIME decoding and transactional storage. [Recipient selection](https://github.com/mbriggs/grail/blob/14d659ed/docs/archive/COVERAGE-HISTORY.md#mailbox-recipients) compares [Rails string routes](https://github.com/rails/rails/blob/72fd525d9c012ecfe8177eeeb7988000a7cd873b/actionmailbox/lib/action_mailbox/router/route.rb) and [address tests](https://github.com/rails/rails/blob/72fd525d9c012ecfe8177eeeb7988000a7cd873b/actionmailbox/test/unit/mail_ext/addresses_test.rb). Grail rejects ambiguous standard fields and matches parsed forwarding addresses. The ticket trial resolves inline files by agent and ticket and matches Ruby Mail on [selected legacy body encodings](https://github.com/mbriggs/grail/blob/14d659ed/docs/archive/COVERAGE-HISTORY.md#ticket-character-sets), preserving file bytes and rejecting lossy decoding. It rejects truncated multipart framing that Mail recovers. The [desk trial](../mailbox/display_test.go) renders plain prose and re-encoded PNGs. [Chromium](../mailbox/testdata/tickets.mjs) checks tracker suppression and reassignment. [Action Mailbox](https://github.com/rails/rails/blob/72fd525d9c012ecfe8177eeeb7988000a7cd873b/actionmailbox/lib/action_mailbox/mail_ext/from_source.rb) supplies the decoding reference. Display policy stays with the application. [Deferred bounce replies](https://github.com/mbriggs/grail/blob/14d659ed/docs/archive/COVERAGE-HISTORY.md#bounce-notifications) match [Action Mailbox](https://github.com/rails/rails/blob/72fd525d9c012ecfe8177eeeb7988000a7cd873b/actionmailbox/lib/action_mailbox/base.rb#L115-L125) and its [bounce tests](https://github.com/rails/rails/blob/72fd525d9c012ecfe8177eeeb7988000a7cd873b/actionmailbox/test/unit/mailbox/bouncing_test.rb). Grail queues the reply with the status change and leaves immediate delivery to the application. Failed receipts and parked jobs use separate retries. [Receipt access](https://github.com/mbriggs/grail/blob/14d659ed/docs/archive/COVERAGE-HISTORY.md#original-receipt-source) compares [Rails source](https://github.com/rails/rails/blob/72fd525d9c012ecfe8177eeeb7988000a7cd873b/actionmailbox/app/models/action_mailbox/inbound_email.rb#L35-L41) and its [fixture test](https://github.com/rails/rails/blob/72fd525d9c012ecfe8177eeeb7988000a7cd873b/actionmailbox/test/unit/inbound_email_test.rb#L12-L14) on both engines. |
| Active Storage | [Campfire files](https://github.com/mbriggs/grail/blob/14d659ed/docs/archive/COVERAGE-HISTORY.md#attachment-downloads) cover authorization, rollback, byte ranges and deletion. [Storage](../storage/README.md) serves binary originals and inline PNGs with one byte range. Rails allows additional configured ranges and inline types. | [Local disk](../storage/README.md#local-disk) is framework-supported for publication and sweeping. [Generated shops](https://github.com/mbriggs/grail/blob/14d659ed/docs/archive/COVERAGE-HISTORY.md#local-disk-publication) own authorization and reference tracking. [SQLite product photos](../examples/sqlite/README.md#shared-product-photos) share local originals, issue revocable thumbnail links and sweep abandoned files. [Rails browser uploads](https://github.com/mbriggs/grail/blob/14d659ed/docs/archive/COVERAGE-HISTORY.md#direct-browser-uploads) use the [public metadata and PUT checks](../storage/README.md#direct-browser-uploads) for SHA-256 and retries on local disk. Applications sign separate upload, edit and read grants. [JPEG previews](https://github.com/mbriggs/grail/blob/14d659ed/docs/archive/COVERAGE-HISTORY.md#jpeg-orientation) honor all eight Exif orientations. [Bucket.Copy](../storage/README.md#private-s3-compatible-storage) checks a competing upload before accepting it. The [shop’s mirror](../examples/sqlite/mirror.go) handles interrupted transfers and late writes. The shop owns reconciliation and supplies authentication for the [S3 operations](https://github.com/rails/rails/blob/72fd525d9c012ecfe8177eeeb7988000a7cd873b/activestorage/lib/active_storage/service/s3_service.rb). [Private remote reads](https://github.com/mbriggs/grail/blob/14d659ed/docs/archive/COVERAGE-HISTORY.md#private-remote-originals) recheck attachment access before releasing full or ranged downloads. [Remote publication](https://github.com/mbriggs/grail/blob/14d659ed/docs/archive/COVERAGE-HISTORY.md#remote-publication) verifies a single PUT before attachment and fences abandoned keys. [Snapshot archives](https://github.com/mbriggs/grail/blob/14d659ed/docs/archive/COVERAGE-HISTORY.md#multipart-snapshot-recovery) compare multipart selection and aborts with the Rails S3 service. Cleanup after a process exit depends on bucket lifecycle rules. |
| Action Text | [Parse](../richtext/content.go) returns sanitized display and plain text. The [document API](../richtext/document.go) separates verification from visibility across posting, editing, indexing and replay. [Trix figures](https://github.com/mbriggs/grail/blob/14d659ed/docs/archive/COVERAGE-HISTORY.md#trix-figure-import) import signed identities into Campfire. Its editor emits canonical tags and reconstructs labels from visible records. [Quoted uploads](https://github.com/mbriggs/grail/blob/14d659ed/docs/archive/COVERAGE-HISTORY.md#quoted-files) follow one authorized file version. [Shared photo captions](https://github.com/mbriggs/grail/blob/14d659ed/docs/archive/COVERAGE-HISTORY.md#shared-photo-captions) cover per-product edits and last-reference cleanup. [Product galleries](https://github.com/mbriggs/grail/blob/14d659ed/docs/archive/COVERAGE-HISTORY.md#product-galleries) preserve repeated figures through Rails editor conversion. [Trix in Chromium](../examples/sqlite/testdata/gallery.mjs) edits multiple groups and moves a quoted group outside its quote. SQLite preserves submitted boundaries, drops nested previews and rechecks visibility across groups. [The gallery form](https://github.com/mbriggs/grail/blob/14d659ed/docs/archive/COVERAGE-HISTORY.md#gallery-form-submissions) covers drag ordering, a caption edit, stale tabs and revocation before submission. [Trix uploads](https://github.com/mbriggs/grail/blob/14d659ed/docs/archive/COVERAGE-HISTORY.md#gallery-uploads) insert new photos through Active Storage JS and bind them on save. Inventory owns the upload listener and persistence. [Private bucket uploads](https://github.com/mbriggs/grail/blob/14d659ed/docs/archive/COVERAGE-HISTORY.md#remote-gallery-uploads) use signed cross-origin PUTs and a verified preview. Provider signing and bucket policies remain application-owned. | [Queued messages](../examples/campfire/web/delivery_test.go) cover revocation between sends. [Web Push](../webpush/README.md) signs and encrypts notifications. [Campfire](../examples/campfire/chat/notifications.go) owns offline selection. [Chromium](../examples/campfire/cmd/worker/testdata/delivery.mjs) decrypts queued previews via a local provider. Live provider delivery remains open. |

### Failed job recovery

Solid Queue [resets execution counters before retry](https://github.com/rails/solid_queue/blob/b9c646a8486ef3e76f70919568cac070276da0e1/app/models/solid_queue/failed_execution.rb)
and [deletes selected jobs on discard](https://github.com/rails/solid_queue/blob/b9c646a8486ef3e76f70919568cac070276da0e1/app/models/solid_queue/execution.rb).
Compare the [retry tests](https://github.com/rails/solid_queue/blob/b9c646a8486ef3e76f70919568cac070276da0e1/test/models/solid_queue/failed_execution_test.rb)
and [bulk discard tests](https://github.com/rails/solid_queue/blob/b9c646a8486ef3e76f70919568cac070276da0e1/test/models/solid_queue/job_test.rb).
Both Grail engines expose inspection, retry and discard through the CLI.
PostgreSQL requires a failure ID. [Retrying the first failure](../job/policy_test.go)
after the same job fails again updates zero rows. SQLite keeps one row per job, so
[the operator selects a job and generation](../examples/sqlite/README.md#recover-failed-labels).
This preserves the worker's deduplication key without letting a stale
command affect a later failure. The [shop upgrade](https://github.com/mbriggs/grail/blob/14d659ed/docs/archive/COVERAGE-HISTORY.md#sqlite-failure-recovery)
exhausts a named printer rule and recovers through the CLI.

### Permitted job arguments

Active Job's [parameter serializer](https://github.com/rails/rails/blob/72fd525d9c012ecfe8177eeeb7988000a7cd873b/activejob/lib/active_job/serializers/action_controller_parameters_serializer.rb)
calls `to_h` and serializes a hash with indifferent access. Its
[argument tests](https://github.com/rails/rails/blob/72fd525d9c012ecfe8177eeeb7988000a7cd873b/activejob/test/cases/argument_serialization_test.rb#L118-L128)
check the envelope. [Inventory](https://github.com/mbriggs/grail/blob/14d659ed/docs/archive/COVERAGE-HISTORY.md#permitted-label-arguments)
uses typed fields from the committed edit. Both deliver the original
count on retry. Go's JSON encoder will accept an arbitrary request map
if an application explicitly queues one. Choose a narrow payload type
and construct it after validation.

### Deferred enqueue

[Active Job](https://github.com/rails/rails/blob/72fd525d9c012ecfe8177eeeb7988000a7cd873b/activejob/lib/active_job/enqueue_after_transaction_commit.rb)
partitions bulk submissions by job class. Its [tests](https://github.com/rails/rails/blob/72fd525d9c012ecfe8177eeeb7988000a7cd873b/activejob/test/cases/enqueue_after_transaction_commit_test.rb)
check hook timing and temporary retry options.
[Solid Queue](https://github.com/rails/solid_queue/blob/b9c646a8486ef3e76f70919568cac070276da0e1/app/models/solid_queue/job.rb)
stores each bulk group in a transaction. [Both Grail adapters](https://github.com/mbriggs/grail/blob/14d659ed/docs/archive/COVERAGE-HISTORY.md#deferred-enqueue)
use explicit groups and managed commit callbacks. The application
selects transaction scopes, captures scheduling options by value and
handles publication errors separately. An enqueue in the original
transaction remains the default for work that must survive a crash.

### Calendar arithmetic in reporting jobs

[Active Support](https://github.com/rails/rails/blob/72fd525d9c012ecfe8177eeeb7988000a7cd873b/activesupport/lib/active_support/duration.rb#L283-L341)
subtracts by negating components and merging matching units.
[Its arithmetic tests](https://github.com/rails/rails/blob/72fd525d9c012ecfe8177eeeb7988000a7cd873b/activesupport/test/core_ext/duration_test.rb#L137-L186)
check values and parts. [Active Job](https://github.com/rails/rails/blob/72fd525d9c012ecfe8177eeeb7988000a7cd873b/activejob/lib/active_job/serializers/duration_serializer.rb)
carries the ordered parts across serialization. Grail's
[Sub and Neg](../calendar/README.md#combining-units) preserve that
order in [queued reports](https://github.com/mbriggs/grail/blob/14d659ed/docs/archive/COVERAGE-HISTORY.md#signed-report-windows).
Grail subtracts directly so equal minimum int64 amounts cancel without
an overflowing intermediate. Its JSON stores signed fixed-point parts
and drops canceled units. A calendar day and 24 hours remain distinct
even when the approximate total is zero.

Rails [orders durations by scalar value](https://github.com/rails/rails/blob/72fd525d9c01/activesupport/lib/active_support/duration.rb#L273-L279)
and [compares across units](https://github.com/rails/rails/blob/72fd525d9c01/activesupport/test/core_ext/duration_test.rb#L90-L99).
[Duration.Compare](../calendar/README.md#comparing-durations) uses fixed
unit values and a wide sum. [Queued reports](https://github.com/mbriggs/grail/blob/14d659ed/docs/archive/COVERAGE-HISTORY.md#duration-ordering)
retain the original parts. Defining Go `IsZero` by the sum would let
`encoding/json` omit a window that changes a deadline.

Rails [weekday occurrences](https://github.com/rails/rails/blob/72fd525d9c01/activesupport/lib/active_support/core_ext/date_and_time/calculations.rb#L388-L405)
exclude today for [all seven targets](https://github.com/rails/rails/blob/72fd525d9c01/activesupport/test/core_ext/date_and_time_behavior.rb#L286-L304).
[Stockroom handoffs](https://github.com/mbriggs/grail/blob/14d659ed/docs/archive/COVERAGE-HISTORY.md#weekday-handoffs) use
`PreviousOccurrence` and `NextOccurrence` for local close times.
A skipped date can move the result to another weekday, as in Rails.

Active Support [skips weekends](https://github.com/rails/rails/blob/72fd525d9c01/activesupport/lib/active_support/core_ext/date_and_time/calculations.rb#L251-L283)
in [both directions](https://github.com/rails/rails/blob/72fd525d9c01/activesupport/test/core_ext/date_and_time_behavior.rb#L144-L205).
[NextWeekday and PreviousWeekday](../calendar/README.md#weekday-handoffs)
cover [Monday closing reports](https://github.com/mbriggs/grail/blob/14d659ed/docs/archive/COVERAGE-HISTORY.md#weekend-arrivals), including
a repeated Sunday hour. Holiday policy belongs to the application.

Active Support multiplies each part by a numeric factor. Grail's
`Scale` accepts signed integers, including zero, and retains fractional
components to the billionth. It reports overflow on use or serialization.
Ruby supports larger integers and fractional multipliers. The comparison
covers the shared range and checks Go overflow separately.

### Date ranges and prices

Active Job serializes [range endpoints](https://github.com/rails/rails/blob/72fd525d9c012ecfe8177eeeb7988000a7cd873b/activejob/lib/active_job/serializers/range_serializer.rb)
recursively and carries [BigDecimal as text](https://github.com/rails/rails/blob/72fd525d9c012ecfe8177eeeb7988000a7cd873b/activejob/lib/active_job/serializers/big_decimal_serializer.rb).
Its [argument tests](https://github.com/rails/rails/blob/72fd525d9c012ecfe8177eeeb7988000a7cd873b/activejob/test/cases/argument_serialization_test.rb)
include an endless date range. [Queued reports](https://github.com/mbriggs/grail/blob/14d659ed/docs/archive/COVERAGE-HISTORY.md#report-arguments-on-retry)
share the range semantics across both adapters. PostgreSQL uses typed
dates and numerics. SQLite uses validated ISO text and retains the JSON
number's digits. Each system reads its own envelope. No additional
serializer or driver dependency was needed.

### Record references

Active Job [deserializes arguments before perform callbacks](https://github.com/rails/rails/blob/72fd525d9c012ecfe8177eeeb7988000a7cd873b/activejob/lib/active_job/execution.rb#L55-L73).
Its [GlobalID tests](https://github.com/rails/rails/blob/72fd525d9c012ecfe8177eeeb7988000a7cd873b/activejob/test/cases/argument_serialization_test.rb#L271-L320)
distinguish missing records, unavailable lookups and duplicate keys.
[Both engines](https://github.com/mbriggs/grail/blob/14d659ed/docs/archive/COVERAGE-HISTORY.md#job-reference-resolution) reload typed
keys on each attempt. The application supplies the lookup so it can
enforce ownership and visibility. Grail stores keys in the queue's
JSON payload and requires an explicit rule to discard deleted records.

### Job continuations

Active Job [serializes steps and cursors](https://github.com/rails/rails/blob/72fd525d9c012ecfe8177eeeb7988000a7cd873b/activejob/lib/active_job/continuable.rb).
Its [tests](https://github.com/rails/rails/blob/72fd525d9c012ecfe8177eeeb7988000a7cd873b/activejob/test/cases/continuation_test.rb)
distinguish progress from repeated errors at the same cursor.
[Both Grail workers](https://github.com/mbriggs/grail/blob/14d659ed/docs/archive/COVERAGE-HISTORY.md#sqlite-job-continuations) resume
a stable logical job in place. A [transactional page](archive/DECISIONS.md#d70-what-does-a-sqlite-checkpoint-commit)
rolls back on error even after cursor advancement. Both engines expose
attempt, priority, resumption count and [submission times](https://github.com/mbriggs/grail/blob/14d659ed/docs/archive/COVERAGE-HISTORY.md#sqlite-submission-times)
via `job.Current`. Active Job [serializes each enqueue](https://github.com/rails/rails/blob/72fd525d9c012ecfe8177eeeb7988000a7cd873b/activejob/lib/active_job/core.rb)
and [resumes through retry](https://github.com/rails/rails/blob/72fd525d9c012ecfe8177eeeb7988000a7cd873b/activejob/lib/active_job/continuable.rb).
Like [Solid Queue](https://github.com/rails/solid_queue/blob/b9c646a8486ef3e76f70919568cac070276da0e1/app/models/solid_queue/job.rb),
Grail assigns a due time even for immediate work. SQLite uses milliseconds
and PostgreSQL uses microseconds. Both engines persist [job settings](https://github.com/mbriggs/grail/blob/14d659ed/docs/archive/COVERAGE-HISTORY.md#sqlite-job-environment).
Rails [captures the zone when constructing a job](https://github.com/rails/rails/blob/72fd525d9c012ecfe8177eeeb7988000a7cd873b/activejob/lib/active_job/core.rb)
and [scopes execution](https://github.com/rails/rails/blob/72fd525d9c012ecfe8177eeeb7988000a7cd873b/activejob/lib/active_job/execution_state.rb)
through exception handling. See the [time zone](https://github.com/rails/rails/blob/72fd525d9c012ecfe8177eeeb7988000a7cd873b/activejob/test/cases/timezones_test.rb)
and [locale tests](https://github.com/rails/rails/blob/72fd525d9c012ecfe8177eeeb7988000a7cd873b/activejob/test/cases/translation_test.rb).
Grail captures both at enqueue because a typed queue can serve several
callers concurrently. Missing settings select application defaults and
UTC independently of the polling context.

### Job notifications

[Active Job](https://github.com/rails/rails/blob/72fd525d9c012ecfe8177eeeb7988000a7cd873b/activejob/lib/active_job/instrumentation.rb)
wraps each perform call, including a handled retry.
[Solid Queue](https://github.com/rails/solid_queue/blob/b9c646a8486ef3e76f70919568cac070276da0e1/app/models/solid_queue/claimed_execution.rb)
reports a list of claimed IDs per process. Both Grail adapters expose a
single claimed ID per poll and one outcome per attempt. This lets a
[SQLite observer](https://github.com/mbriggs/grail/blob/14d659ed/docs/archive/COVERAGE-HISTORY.md#sqlite-job-events) distinguish a stored
retry from a failed acknowledgement. SQLite commits the claim separately
even for transactional work. PostgreSQL can claim and execute together.
SQLite reports [recurring attempts](https://github.com/mbriggs/grail/blob/14d659ed/docs/archive/COVERAGE-HISTORY.md#sqlite-recurring-work)
and [explicit dispatch](https://github.com/mbriggs/grail/blob/14d659ed/docs/archive/COVERAGE-HISTORY.md#sqlite-job-dispatch).

### Job batches

Solid Queue [finalizes drained batches](https://github.com/rails/solid_queue/blob/b9c646a8486ef3e76f70919568cac070276da0e1/app/models/solid_queue/batch.rb)
and [orders the callback pair](https://github.com/rails/solid_queue/blob/b9c646a8486ef3e76f70919568cac070276da0e1/app/models/solid_queue/batch/callbacks.rb).
Its [tests](https://github.com/rails/solid_queue/blob/b9c646a8486ef3e76f70919568cac070276da0e1/test/models/solid_queue/batch_test.rb)
race additions and completion. Grail uses explicit membership and
[immutable callback snapshots](../job/README.md#job-batches).
[SQLite](https://github.com/mbriggs/grail/blob/14d659ed/docs/archive/COVERAGE-HISTORY.md#sqlite-job-batches) defers completion after a
member finishes to a [maintenance poller](archive/DECISIONS.md#d69-when-does-sqlite-finish-a-batch).
The generated shop checks a printed product before issuing its audit.
[Solid Queue](https://github.com/rails/solid_queue/blob/b9c646a8486ef3e76f70919568cac070276da0e1/app/models/solid_queue/batch/sweepable.rb)
also repairs missing completion callbacks after bulk deletion. Its sweep
tracks stale executions and abandoned starts separately. SQLite starts
batches atomically and counts members with triggers. Its [sweep events](https://github.com/mbriggs/grail/blob/14d659ed/docs/archive/COVERAGE-HISTORY.md#sqlite-batch-notifications)
report attempts and committed finishes. A failed callback pair retains
a fixed diagnostic to keep arguments and SQL errors out of logs.
[Callback producers](https://github.com/mbriggs/grail/blob/14d659ed/docs/archive/COVERAGE-HISTORY.md#sqlite-callback-producers) apply
enqueue hooks on both engines. Solid Queue runs Active Job callbacks
during finalization. Grail defers marked pairs to a registered poller
and decodes typed arguments before the hook. It checks the selected
outcome and finish together. Ordinary maintenance cannot bypass a
required producer on an upgraded deployment.

[Individual hooks](https://github.com/mbriggs/grail/blob/14d659ed/docs/archive/COVERAGE-HISTORY.md#individual-sqlite-job-hooks) follow
Active Job's enqueue and perform ordering on both engines. Returning
without calling next is the Go equivalent of throwing `:abort`.
A rejected submission returns `job.ErrAborted` so the caller can
choose whether to keep its own transaction. A skipped perform runs
the discard path. External effects still require idempotency.

### Retry and discard rules

Active Job [groups errors by declaration](https://github.com/rails/rails/blob/72fd525d9c012ecfe8177eeeb7988000a7cd873b/activejob/lib/active_job/exceptions.rb).
Its [tests](https://github.com/rails/rails/blob/72fd525d9c012ecfe8177eeeb7988000a7cd873b/activejob/test/cases/exceptions_test.rb)
distinguish shared and independent attempt counts. Both engines use
[stable rule names](https://github.com/mbriggs/grail/blob/14d659ed/docs/archive/COVERAGE-HISTORY.md#retry-budgets) and search in Go slice
order. Rails searches declarations from the bottom up. A Grail worker
parks unhandled exhaustion for inspection. A successful rule callback
can consume it. SQLite keeps its fixed delay for unmatched failures.
PostgreSQL uses exponential backoff. Rails can run several after-discard
callbacks even when one raises. Grail runs the rule handler and one
stop hook in a single savepoint and rolls back on the first failure.

### Recurring work

Solid Queue [schedules timers](https://github.com/rails/solid_queue/blob/b9c646a8486ef3e76f70919568cac070276da0e1/lib/solid_queue/scheduler/recurring_schedule.rb)
and [records occurrences](https://github.com/rails/solid_queue/blob/b9c646a8486ef3e76f70919568cac070276da0e1/app/models/solid_queue/recurring_execution.rb).
Compare its [static and dynamic tasks](https://github.com/rails/solid_queue/blob/b9c646a8486ef3e76f70919568cac070276da0e1/test/models/solid_queue/recurring_task_test.rb).
Both Grail engines persist the next instant across restarts, so downtime
can produce catch-up work. [SQLite](https://github.com/mbriggs/grail/blob/14d659ed/docs/archive/COVERAGE-HISTORY.md#sqlite-recurring-work)
uses one writer per occurrence and supports static sync, transactional
dynamic registration, marker cleanup and CLI inspection. PostgreSQL
also offers concurrent dispatch. [Both schedulers](https://github.com/mbriggs/grail/blob/14d659ed/docs/archive/COVERAGE-HISTORY.md#recurring-enqueue-callbacks)
run typed enqueue hooks. Solid Queue runs callbacks before its unique
occurrence insert. On replay its transaction rolls back, but the callback
has already run. Grail checks the retained marker under the writer lock
first to avoid repeating application work. A veto in Grail also rolls
back the hook's database writes.
[Solid Queue](https://github.com/rails/solid_queue/blob/b9c646a8486ef3e76f70919568cac070276da0e1/app/models/solid_queue/recurring_task.rb)
reports the Active Job UUID of a successful occurrence. Grail reports
the stored job ID. Both distinguish duplicate skips from enqueue errors.
Grail enqueues typed payloads. Ruby command strings have no equivalent.

### Queue controls

Solid Queue [stores pauses](https://github.com/rails/solid_queue/blob/b9c646a8486ef3e76f70919568cac070276da0e1/app/models/solid_queue/queue.rb)
and [excludes paused names from claims](https://github.com/rails/solid_queue/blob/b9c646a8486ef3e76f70919568cac070276da0e1/app/models/solid_queue/queue_selector.rb).
Its [queue tests](https://github.com/rails/solid_queue/blob/b9c646a8486ef3e76f70919568cac070276da0e1/test/unit/queue_test.rb)
cover zero work, pause, resume and ready age. Grail's [SQLite controls](../examples/sqlite/README.md#inspect-and-pause-labels)
and [PostgreSQL controls](../job/admin_postgres.go) keep empty paused queues
discoverable so operators can resume them. Solid Queue lists names
from jobs alone. Grail computes fresh counts per call and uses the
eligibility timestamp for latency. Solid Queue measures from insertion
into ready executions, which can occur later during dispatch.
[Claim tests](https://github.com/mbriggs/grail/blob/14d659ed/docs/archive/COVERAGE-HISTORY.md#sqlite-queue-controls) cover both sides
of a pause.

Solid Queue's [batched discard](https://github.com/rails/solid_queue/blob/b9c646a8486ef3e76f70919568cac070276da0e1/app/models/solid_queue/execution.rb)
keeps newly unblocked work outside a clear. [PostgreSQL](../job/admin_postgres.go)
uses admission IDs. [SQLite](../examples/sqlite/README.md#clear-ready-labels)
protects jobs released or retried between pages under
[D66](archive/DECISIONS.md#d66-which-sqlite-jobs-can-a-batched-clear-remove).
The [regressions](https://github.com/mbriggs/grail/blob/14d659ed/docs/archive/COVERAGE-HISTORY.md#clearing-ready-jobs) cover partial failure,
leased work and new admissions. Both engines preserve the waiter
promoted by deleting its predecessor.

### Shared concurrency keys

Solid Queue [records the semaphore each job acquired](https://github.com/rails/solid_queue/blob/b9c646a8486ef3e76f70919568cac070276da0e1/app/models/solid_queue/job/concurrency_controls.rb).
Grail uses per-job reservations. [SQLite](archive/DECISIONS.md#d67-how-do-sqlite-jobs-share-capacity)
counts indexed holders under its writer lock. Both engines use renewable
leases to protect running jobs and fence stale completions. Solid Queue
dispatches a scheduled group by job ID. Grail gives priority precedence
within each due page. Both engines support standalone dispatch and manual
release. SQLite worker polls also dispatch globally. Its [dispatcher](https://github.com/mbriggs/grail/blob/14d659ed/docs/archive/COVERAGE-HISTORY.md#sqlite-job-dispatch)
checks expiry on each pass and runs batch maintenance between pages to
share the writer. Solid Queue runs [maintenance](https://github.com/rails/solid_queue/blob/b9c646a8486ef3e76f70919568cac070276da0e1/lib/solid_queue/dispatcher/maintenance.rb)
separately. Its [instrumentation tests](https://github.com/rails/solid_queue/blob/b9c646a8486ef3e76f70919568cac070276da0e1/test/integration/instrumentation_test.rb)
check dispatch sizes and released IDs. Solid Queue also
[releases the next waiter](https://github.com/rails/solid_queue/blob/b9c646a8486ef3e76f70919568cac070276da0e1/app/models/solid_queue/job/concurrency_controls.rb)
when destroying a ready job. SQLite reports [committed transfers](https://github.com/mbriggs/grail/blob/14d659ed/docs/archive/COVERAGE-HISTORY.md#sqlite-automatic-promotions)
during dispatch, sweeps, worker polls, acknowledgements and managed
clears. Observers receive the digest of the concurrency key. Raw
SQLite transactions expose no commit hook.

### Worker lifecycle

Solid Queue [registers and heartbeats](https://github.com/rails/solid_queue/blob/b9c646a8486ef3e76f70919568cac070276da0e1/app/models/solid_queue/process.rb)
each process. Its [pruning tests](https://github.com/rails/solid_queue/blob/b9c646a8486ef3e76f70919568cac070276da0e1/test/models/solid_queue/process_test.rb)
expect claimed jobs to fail when a process expires. Grail keeps process
and job deadlines independent. Both engines share worker hooks, drain,
restart and CLI inspection. [SQLite](https://github.com/mbriggs/grail/blob/14d659ed/docs/archive/COVERAGE-HISTORY.md#sqlite-worker-registration)
checks replacement after failed cleanup and live leases after pruning.
[SQLite scheduling and dispatch](https://github.com/mbriggs/grail/blob/14d659ed/docs/archive/COVERAGE-HISTORY.md#sqlite-scheduler-and-dispatcher-supervision)
share group startup and replacement. Solid Queue’s [scheduler](https://github.com/rails/solid_queue/blob/b9c646a8486ef3e76f70919568cac070276da0e1/lib/solid_queue/scheduler.rb)
lists task keys per process. Grail exposes the shared schedule through
`jobs:recurring`. Both engines expose dispatcher settings. The
[Unix process tests](https://github.com/mbriggs/grail/blob/14d659ed/docs/archive/COVERAGE-HISTORY.md#sqlite-unix-child-processes)
exercise file-backed SQLite alongside PostgreSQL. Solid Queue's
[fork supervisor](https://github.com/rails/solid_queue/blob/b9c646a8486ef3e76f70919568cac070276da0e1/lib/solid_queue/fork_supervisor.rb)
and [lifecycle tests](https://github.com/rails/solid_queue/blob/b9c646a8486ef3e76f70919568cac070276da0e1/test/integration/forked_processes_lifecycle_test.rb)
cover worker replacement and parent loss. Grail re-executes the
application, registers each service and uses an inherited pipe to
start draining when the parent disappears. A crashed worker's job
remains leased until expiry. The live Ruby comparison covers process
pruning. The Unix signal scenarios use Grail binaries.

The [live handler comparison](https://github.com/mbriggs/grail/blob/14d659ed/docs/archive/COVERAGE-HISTORY.md#pruning-during-a-live-claim)
exercises Solid Queue's [claim finalization](https://github.com/rails/solid_queue/blob/b9c646a8486ef3e76f70919568cac070276da0e1/app/models/solid_queue/claimed_execution.rb#L130-L150)
and [stale performer case](https://github.com/rails/solid_queue/blob/b9c646a8486ef3e76f70919568cac070276da0e1/test/models/solid_queue/claimed_execution_test.rb#L49-L70).
Both prevent a stale return from releasing another concurrency slot.
Grail waits for the job lease to expire before transferring capacity.
That protects an active attempt from a missed process heartbeat and
can delay recovery after an actual crash.

### Worker configuration

Solid Queue's [check command](https://github.com/rails/solid_queue/blob/b9c646a8486ef3e76f70919568cac070276da0e1/lib/solid_queue/cli.rb#L38-L42)
exits unsuccessfully for invalid configuration. Its
[tests](https://github.com/rails/solid_queue/blob/b9c646a8486ef3e76f70919568cac070276da0e1/test/unit/configuration_test.rb#L309-L335)
allow a small connection pool with a warning. The
[live comparison](https://github.com/mbriggs/grail/blob/14d659ed/docs/archive/COVERAGE-HISTORY.md#worker-configuration-checks) checks the
same verdicts. Grail validates typed process groups and reports the first
error. The [application command](archive/DECISIONS.md#d84-where-does-worker-configuration-get-checked)
owns dependency checks and pool sizing. There is no YAML fallback.

### Job priority

Solid Queue [orders executions](https://github.com/rails/solid_queue/blob/b9c646a8486ef3e76f70919568cac070276da0e1/app/models/solid_queue/execution.rb)
by ascending priority and job ID. Its [claim tests](https://github.com/rails/solid_queue/blob/b9c646a8486ef3e76f70919568cac070276da0e1/test/models/solid_queue/ready_execution_test.rb)
distinguish ordered queue names from a wildcard. Both engines
[support priority inside a queue](https://github.com/mbriggs/grail/blob/14d659ed/docs/archive/COVERAGE-HISTORY.md#sqlite-priority).
Both also select across registered handlers. Grail preserves
global priority when queues are paused. Solid Queue expands a wildcard
to individual queue names in that case. [SQLite selection](https://github.com/mbriggs/grail/blob/14d659ed/docs/archive/COVERAGE-HISTORY.md#sqlite-queue-selection)
compares at most one candidate per queue within one writer turn. Prefix
matches use lexical order so plans and handler registration order cannot
change the winner. An unmatched pattern fails at setup to expose typos.
Solid Queue allows empty matches.

## Supporting application behavior

[signed](../signed/README.md), [calendar](../calendar/README.md) and
[report](../report/README.md) cover selected Active Support wire formats,
time arithmetic and error delivery. [Stockroom](https://github.com/mbriggs/grail/blob/14d659ed/docs/archive/COVERAGE-HISTORY.md#regional-editor) carries the editor's
locale through validation, retries and the staff callback. The
[application catalog](archive/DECISIONS.md#d72-where-do-translated-messages-live)
uses a French parent for the subject and Canadian French for the body.
[Active Job](https://github.com/rails/rails/blob/72fd525d9c012ecfe8177eeeb7988000a7cd873b/activejob/lib/active_job/execution_state.rb)
scopes the locale around execution. Grail passes it in the job context.
[Stockroom reporting](https://github.com/mbriggs/grail/blob/14d659ed/docs/archive/COVERAGE-HISTORY.md#adjacent-business-days) resolves
[each date separately](../calendar/README.md#reporting-by-date) in the
enqueued zone. Rails [Date#beginning_of_day](https://github.com/rails/rails/blob/72fd525d9c012ecfe8177eeeb7988000a7cd873b/activesupport/lib/active_support/core_ext/date/calculations.rb#L67-L69)
uses the [active zone](https://github.com/rails/rails/blob/72fd525d9c012ecfe8177eeeb7988000a7cd873b/activesupport/test/core_ext/date_ext_test.rb#L300-L305).
Grail takes an explicit location and uses the following date as an
exclusive end so query precision stays with the database.

Rails [Date#all_week](https://github.com/rails/rails/blob/72fd525d9c012ecfe8177eeeb7988000a7cd873b/activesupport/lib/active_support/core_ext/date_and_time/calculations.rb#L360-L364)
returns an inclusive date range. Its [tests](https://github.com/rails/rails/blob/72fd525d9c012ecfe8177eeeb7988000a7cd873b/activesupport/test/core_ext/date_ext_test.rb#L341-L344)
cover the default Monday and an explicit Sunday.
[WeekBounds](../calendar/README.md#reporting-by-date) requires the first
weekday and location at the call site. [Weekly product reports](https://github.com/mbriggs/grail/blob/14d659ed/docs/archive/COVERAGE-HISTORY.md#weekly-product-reports)
use midnight on the day after the final date as the exclusive upper bound.

The same convention applies to [months, quarters and years](https://github.com/mbriggs/grail/blob/14d659ed/docs/archive/COVERAGE-HISTORY.md#calendar-product-reports).
Rails [builds ranges from calendar dates](https://github.com/rails/rails/blob/72fd525d9c012ecfe8177eeeb7988000a7cd873b/activesupport/lib/active_support/core_ext/date_and_time/calculations.rb#L366-L379).
Its [June example](https://github.com/rails/rails/blob/72fd525d9c012ecfe8177eeeb7988000a7cd873b/activesupport/test/core_ext/date_ext_test.rb#L346-L356)
selects April through June for the quarter. Grail takes the month directly
and resolves both endpoints before the database query. Fiscal periods
remain application-defined.

[Nested error paths](https://github.com/mbriggs/grail/blob/14d659ed/docs/archive/COVERAGE-HISTORY.md#indexed-validation-errors) compare
Active Record's [association and submitted indices](https://github.com/rails/rails/blob/72fd525d9c012ecfe8177eeeb7988000a7cd873b/activerecord/lib/active_record/associations/nested_error.rb#L17-L38)
with [inventory](../examples/sqlite/README.md#locate-a-rejected-child).
Rails maps the [ordered input values](https://github.com/rails/rails/blob/72fd525d9c012ecfe8177eeeb7988000a7cd873b/activerecord/lib/active_record/nested_attributes.rb#L500-L556).
Go's form map loses key order. Inventory orders each group numerically
before counting rejected additions. The order can differ from Rack when
a client sends decimal keys out of sequence.

[Active Model's grouped JSON](https://github.com/rails/rails/blob/72fd525d9c012ecfe8177eeeb7988000a7cd873b/activemodel/lib/active_model/errors.rb#L270-L298)
and [symbolic error queries](https://github.com/rails/rails/blob/72fd525d9c012ecfe8177eeeb7988000a7cd873b/activemodel/test/cases/errors_test.rb#L469-L487)
match [typed issues](../model/README.md) with explicit messages.
[Stockroom](https://github.com/mbriggs/grail/blob/14d659ed/docs/archive/COVERAGE-HISTORY.md#validation-messages) negotiates 422 responses
independently of request encoding. Use `All` for codes and ordering across
fields. Rails validator option matching remains outside this interface.

[Active Model](https://github.com/rails/rails/blob/72fd525d9c012ecfe8177eeeb7988000a7cd873b/activemodel/lib/active_model/error.rb#L69-L108)
can override model-level translations with an explicit message. Stockroom
keeps the issue text as a final fallback. [Failure reports](https://github.com/mbriggs/grail/blob/14d659ed/docs/archive/COVERAGE-HISTORY.md#stockroom-reporting)
exercise route and job metadata and provider errors persisted for retry.
The [Campfire guide](../examples/campfire/README.md#where-to-put-a-change)
also exposes asset invalidation, browser behavior and JavaScript dependencies.
[Asset tests](../examples/campfire/web/assets_test.go) exercise
compatible changes with an older open tab. Rails' `AssetUrlHelper#asset_path`
delegates to the pipeline or takes the public path. [Grail](../web/README.md#public-assets)
resolves local files through `Assets.Path` and serves stable URLs directly.
It limits lookup to one public directory. Nested trees, host selection,
dependency rewriting and old revision retention remain application work.

### Request tracing and shutdown

Action Dispatch's `middleware/request_id.rb` echoes sanitized incoming
IDs. [Grail generates its own](../web/README.md#request-ids). Active Job
serializes job identity and emits enqueue and perform notifications.
Solid Queue records provider IDs for bulk enqueues. [Stockroom](https://github.com/mbriggs/grail/blob/14d659ed/docs/archive/COVERAGE-HISTORY.md#request-correlation)
groups the batch by request, then distinguishes deliveries by job ID
and attempt. [Bulk submission](https://github.com/mbriggs/grail/blob/14d659ed/docs/archive/COVERAGE-HISTORY.md#bulk-label-runs) on both
engines reports the submitted count without returning provider IDs.
Active Job groups by adapter. Grail callers group typed values by queue
and pass a batch ID explicitly. SQLite protects multiple inserts with a
savepoint. A PostgreSQL COPY error can abort the caller's transaction.
Both engines carry request IDs into attempt reports. In generated shops,
[TestPasswordReset](../cmd/grail/testdata/passwords.go) fails delivery once,
checks request and message IDs across retry, checks worker event logs for
reset data and verifies the next request gets a fresh ID. [SQLite
job events](https://github.com/mbriggs/grail/blob/14d659ed/docs/archive/COVERAGE-HISTORY.md#sqlite-job-events) trace a rolled-back label
and a committed edit through retry and completion. A retry updates
the same job in place, so it emits no second enqueue.

[Campfire room deletion](../examples/campfire/web/room_cleanup_test.go)
keeps the HTTP request ID across both job attempts. Grail propagates
the ID. Campfire deletes one message at a time, so a dependent boost
blocks the second deletion while the first stays committed. The retry
finishes after the restriction clears. The [Campfire worker](../examples/campfire/cmd/worker/report_test.go)
and [generated worker](../cmd/grail/boot_test.go) log job identity without
the invalid payload. Both generated shops start separate web and worker
processes and exit cleanly on interrupt. [TestServerGroup](../cmd/grail/server_test.go)
sends Ctrl-C to the whole process group through Campfire’s copy of the
generated launcher and checks the exit status after both children drain.
[SQLite inventory](../examples/sqlite/queue_test.go)
tests completion, cancellation and a concurrent printer failure during shutdown.

### Application request tests

Rails' `ActionDispatch::Integration::Session` and the independent users
in `actionpack/test/controller/integration_test.rb` guide
[webtest](../web/webtest/README.md). Each session owns a cookie jar and
sends requests directly to the application's handler. Tests submit rendered
tokens explicitly through real form protection. The session has one origin.
Use a separate session for a second user and Chromium for browser policies.
[Request verification](https://github.com/mbriggs/grail/blob/14d659ed/docs/archive/COVERAGE-HISTORY.md#request-sessions) includes uploads
and password delivery on both engines.

Active Record's `test_fixtures.rb` lets a test opt out of wrapping
transactions. Generated PostgreSQL CRUD tests retain rollback. When a
worker needs a committed job, [testdb](../testdb/README.md) creates
a database per test. Action Mailer's `capture_emails` measures the change
in a shared delivery list. Grail's [delivery test](https://github.com/mbriggs/grail/blob/14d659ed/docs/archive/COVERAGE-HISTORY.md#committed-application-tests)
injects a local capture function into the generated mailer and calls its
poll function explicitly. This covers delivery through the real queue
on both engines. Provider acceptance remains outside that check.

Active Record reuses loaded fixtures inside transactional tests. For tests
that commit, [SQLiteFixture](../testdb/README.md#reuse-a-sqlite-starting-state)
copies a small seeded database per call. Apps choose the seed and keep
time-sensitive setup per test.

Rails counts SQL events inside an assertion block. Grail's
[SQLite query counter](../testdb/README.md#count-sqlite-calls) counts
driver calls on one test pool across request handlers and transactions.
A script sent in one call counts once. PostgreSQL tests can use the
native pgx query tracer.

[SQLite capture](https://github.com/mbriggs/grail/blob/14d659ed/docs/archive/COVERAGE-HISTORY.md#sqlite-mail-capture) compares the same
sequential deliveries with Action Mailer's test helper. Like PostgreSQL,
SQLite commits each message with its job and lists by job ID. Rails
appends in delivery order. The difference matters when a priority queue
runs a later job first.

[Fresh shop tests](../cmd/grail/new_test.go) exercise checkout development
and edited files. The [distribution rehearsal](https://github.com/mbriggs/grail/blob/14d659ed/docs/archive/COVERAGE-HISTORY.md#public-imports)
installs versioned tools and runs public application tests on both engines
without a checkout replacement. The rehearsal includes a prior Grail revision,
captured mail, edited files and pending jobs. Public registry resolution
requires a published tag.

## Campfire SQLite checkpoints

Campfire opts into [background checkpoints](../record/sqlite/README.md)
for server and worker pools. SQLite coordinates concurrent attempts.
Once elects a leader across forked processes. Generated shops keep
automatic checkpoints given the [measured disk cost](https://github.com/mbriggs/grail/blob/14d659ed/docs/archive/COVERAGE-HISTORY.md#sqlite-checkpoint-ownership).

## Campfire sounds

Campfire owns the [sound catalog](../examples/campfire/web/helpers/sounds.go) and
command syntax. A typed partial renders the same control in live posts,
history and search. The composer gets its pending labels from the same
catalog. A [live comparison](https://github.com/mbriggs/grail/blob/14d659ed/docs/archive/COVERAGE-HISTORY.md#campfire-sounds) found two
playback attempts for the sender in Once. Grail plays each new arrival
once, after reconciling the HTTP and Cable deliveries by message ID.

## Campfire message files

Rails Strong Parameters allows UploadedFile. [params](../params/README.md#file-fields)
accepts one explicitly permitted multipart header and [web](../web/README.md#files-and-secrets)
supports streaming after size checks. [OpenUpload](../storage/README.md#identifying-an-upload)
identifies media from a 512-byte prefix. Rails passes up to 4 KiB,
the filename and the declared type to Marcel. Grail ignores the extension.
[Campfire](../examples/campfire/chat/files.go)
owns the room membership query, size policy and SQLite file table.
History loads the name and preview flag in the message query. Originals
and PNG previews use [storage](../storage/README.md) for range handling.
Campfire owns its image viewer and native file sharing controls.
TestBrowsersMessageFiles uses real Chromium downloads with a simulated
share sheet. Once’s six sharing tests and file menu case passed with
45 assertions. Grail uses the filename as the title in both the viewer
and the menu. Chromium checks that switching pictures after a refused
share sends only the new file's bytes and metadata.
[Upload limits](../examples/campfire/README.md) accept Once's decimal
sizes and explicit zero. Grail defaults to 1 MiB and rejects invalid
configuration. Once defaults to unlimited and logs invalid values.
Grail rejects a file over the configured limit with 400 or an oversized
request with 413. Once returns 422 for a rejected attachment.
[Once's attachment menu](https://github.com/basecamp/once-campfire/blob/8a58768a38d3a6e77cdedcf4a0d39fef66e0fe93/app/views/messages/_actions_menu.html.erb#L26-L39)
offers Download and Share. [Campfire](../examples/campfire/web/testdata/files.mjs)
likewise offers Reply only on messages without an attachment.
The [Once helper tests](https://github.com/basecamp/once-campfire/blob/8a58768a38d3a6e77cdedcf4a0d39fef66e0fe93/test/helpers/messages_helper_test.rb#L134-L160)
cover files already embedded in rich text. The [inline file test](../examples/campfire/web/testdata/inline-file.mjs)
checks that a prepared image inside a blockquote shows its name and
size without loading a preview. Grail resolves
signed references only in the original room and invalidates them on
replacement or deletion.
[Media playback](../examples/campfire/web/testdata/media.mjs) exercises
seeking and playback in Chromium with WAV and WebM. Once's audio,
video and message helper tests passed 114 assertions. Campfire owns
the microphone and preview UI. [TestBrowsersVoiceNotes](../examples/campfire/web/testdata/voice.mjs)
feeds a Web Audio tone to Chromium's MediaRecorder, checks permission
races and track release, and plays the stored clip. Disabling WebM repair
failed the duration check. Once's five recording tests passed 48 assertions.
[Audio duration](../storage/media/audio.go) uses the first audio stream
or the container. Once analyzes an attachment when posting. Grail runs
ffprobe in the media worker and shows the result on subsequent reads.
[Video preparation](../storage/media/README.md) generates a PNG poster
and an optional MP4. Once uses a WebP poster. Campfire publishes completed outputs
in a [background job](../examples/campfire/chat/media.go) with the
replacement stream. [Verification](https://github.com/mbriggs/grail/blob/14d659ed/docs/archive/COVERAGE-HISTORY.md#campfire-video-playback)
covers the original, remux, transcode and partial failure paths.
Playwright Firefox and WebKit played the MP4. Physical microphones
and Safari remain unverified.

## Campfire search

[Recent searches](../examples/campfire/accounts/search.go) belong to the user.
Once finds or creates a row and touches its timestamp. SQLite instead
replaces a unique user and query pair in one statement and trims to ten
by insertion order. This works because no other record refers to a
history entry. Grail skips blank queries. [Search](../examples/campfire/web/controllers/searches_controller.go)
records POSTs and clears history through a collection DELETE. Once can
reuse a cached response per session and database version. Grail sends
`no-store` on the page containing masked tokens and checks membership
on every request. There is no server-side response cache for this page.

[Once](https://github.com/basecamp/once-campfire/blob/8a58768a38d3a6e77cdedcf4a0d39fef66e0fe93/app/models/message/searchable.rb)
probes 1,000 matches and falls back to a scoped query. Grail checks
membership for every match, takes the 100 newest by time and displays
those in ascending order. Imported messages have new IDs but old times,
so the ID order can't stand in for the time. Both use Porter stemming
and quote operator words. Grail indexes stored text with placeholders
for signed slots so a name cannot survive revocation in the index.
File-only messages use the filename. [Existing rows](../examples/campfire/README.md)
need a separate backfill.

## Campfire link previews

Once uses Opengraph::Fetch with RestrictedHTTP::PrivateNetworkGuard.
[publichttp](../publichttp/README.md) provides address checks and pinned
connections. [Campfire](../examples/campfire/opengraph/fetch.go) owns the
Twitter rewrite, metadata rules and image checks. The authenticated
[endpoint](../examples/campfire/web/controllers/messages/unfurl_links_controller.go) accepts JSON and forms.
[Lexxy](../examples/campfire/web/assets/composer.js) inserts a signed snapshot.
[Campfire](../examples/campfire/chat/preview.go) rebuilds the card when
displaying or editing the message. Quoting removes the card and retains
the link. Only signed cards render as previews. Unsigned cards in stored
messages no longer turn into signed snapshots when someone edits the message.

## Campfire session and profile controllers

[Sign-in](../examples/campfire/web/controllers/authentication/sessions_controller.go) follows Rails Campfire’s
`SessionsController` exemptions for new and create. [Profile changes](../examples/campfire/web/controllers/users/profiles_controller.go)
inherit authentication. Campfire decides when to challenge a password and
which failures count toward a limit. The [SQLite query test](../examples/campfire/web/session_queries_test.go)
counts one statement for the form, three for a wrong password, five for
successful sign-in and four for the profile with a transfer link.

Campfire chooses the destination and wording of each [notice](../examples/campfire/web/controllers/application_controller.go).
Grail’s [FlashStore](../web/flash_store.go) matches the destination and
stages cookie deletion. A [failed after filter](../examples/campfire/web/profile_staging_test.go)
discards the private profile and three staged cookies. The next successful
request displays the pending notice exactly once.

[Rooms](../examples/campfire/web/controllers/rooms/rooms_controller.go) use one action for navigation
and permalinks. [Message history](../examples/campfire/web/controllers/messages/messages_controller.go)
reuses cards across requests while rendering the surrounding page for
each viewer. See the [query comparison](research/builds.md#campfire-cutover)
and [concurrent reload checks](../examples/campfire/web/controllers/messages/history_reload_test.go).
The [feature audit](research/campfire.md) distinguishes shared rendering
mechanics from decisions about room visibility and who receives an update.

## Review of dc6d5c1

This review predates the generated shop comparisons for email, enums
and JSON preferences. The [roadmap](roadmap.md) tracks the remaining
application, ownership and scale checks.

| Finding | Evidence and next check |
| --- | --- |
| Cross-package associations are missing | [Deliberate boundary](archive/DECISIONS.md#d100-where-do-generated-associations-stop). Verify foreign keys and consumer-owned views in a split shop. |
| A split build needs 1.6 GB | The [serial trial](archive/record.md#package-boundary-trial) reports one compiler process. Measure the entire build as well. |
| Extended CONNECT can reach a nil connection | Did not reproduce. [Rejected handshakes and shutdown](../actioncable/interruption_test.go) cover HTTP/2 CONNECT, missing hijacking support and a blocked welcome write with coder/websocket v1.8.15. |
| Inherited selectors can name absent actions | [Grail](../web/filter_binding_test.go) rejects them at registration. [Strict Rails](../web/testdata/filters.rb) rejects them during dispatch. Keep startup validation under D56. |
| Forwarded scheme casing | Action Dispatch over Rack treated `HTTPS` and `HtTpS` as insecure on a plain HTTP hop. [Grail](../web/proxy_test.go) rejects both with 400 from a trusted proxy. Keep the [lowercase proxy contract](../web/README.md) to prevent a silent downgrade. |
| Logical assets and disconnected clients | [Logical assets](../web/assets_test.go) now allow shared revalidation unless setting cookies. [Committed writes](../web/report_test.go) skip reports for isolated broken pipes and connection resets. |
| Empty scopes can yield aggregate rows | Fixed. [Direct and nested counts](../arel/empty_group_test.go) reproduced an extra row on both engines. Ordinary empty input still produces totals. |
| Bare joins and lock order | PostgreSQL 18.7 planned identical operators, indexes and costs for 1, 8 and 12 direct or derived parent joins over 10,000 rows with both collapse limits at 8. Unconditionally unwrapping a [lateral join](../arel/lock_test.go) caused SQLSTATE 42601. Keep the wrapper and the [documented lock strength precondition](archive/AREL.md). |
| Migration contention and driver errors | Competing [SQLite writers](../migrate/sqlite_test.go) and [PostgreSQL migrators](../migrate/migrate_test.go) receive `ErrLocked`. Keep immediate refusal. This does not bound DDL waits. [SQLite hooks](../record/sqlite/commit_test.go) require a single known rejection. Drivers without the tested modernc error contract remain unverified. See [operational follow-ups](roadmap.md#after-v01). |
| Missing sources and invalid sort expressions can compile | Fixed. [Compiler regressions](../arel/omission_test.go) distinguish an explicit SQLite empty name from a missing source and validate omitted orders without adding binds. |
| Priority filters can miss ownership changes | [Grouped updates](../arel/priority_write_test.go) now recheck direct columns after a PostgreSQL lock wait. Joined priorities stay inside the key query. [Rails and Grail](../record/pg/value_order_rails_test.go) both retain all rows for an empty list with filtering off. |
| Signed references bypass HTML5 repair | [Display and editor output](../richtext/edit_test.go) reproduced invalid list nesting. Scan now binds verified IDs after repair. [Chromium](../richtext/browser_test.go) checks the DOM, visible tokens and a second edit after revocation. |
| Restoration and migration history | [psql](../migrate/restore_test.go) now reports a line and SQLSTATE without forwarding raw diagnostics. [Repeated versions](../migrate/boundary_test.go) revert once. [SQLite](../migrate/sqlite_test.go) rolls back a Rails text version `001` by numeric identity. |
| Expression indexes miss non-default operator classes | [PostgreSQL inspection](../schema/schema_test.go) now flags a second expression key with `text_pattern_ops` in all five pgx modes. |
| Generator target and metadata | An engine-neutral hand-built table with a function emitted PostgreSQL calls for SQLite. [SQLite generation](../recordgen/sqlite_test.go) now rejects it by name. [PostgreSQL tests](../recordgen/source_test.go) reject lookalike extension types before emitting source and check that a function result’s original has no revision chain. [Literal recognition](../recordgen/defaults_test.go) leaves parenthesized sums and concatenations to SQLite. |
| Filter fields lost on failure | [Controller tests](../web/report_test.go) reproduced lost fields on action errors, direct reports, panic and rollback after cancellation. [Deriving the request context](../web/README.md#request-failures) now preserves them. Three 300 ms runs of a filtered 204 through ReportErrors on the M5 Pro went from 952 B and 14 allocations to 1,008 B and 16. |
| Nested SQLite writes | [Campfire posts](../examples/campfire/chat/creation_test.go) and [inventory edits](../examples/sqlite/stock_test.go) accept a pool or managed transaction. Like Rails `requires_new: true`, a nested failure rolls back to a savepoint. Outer rollback still discards released work. |
| Tracing decorators lose callbacks | [PostgreSQL regression](../record/pg/transaction_test.go) reproduced rejection after a forwarded pool Begin. Grail now recognizes the returned pool transaction. Managed savepoints transfer callbacks to the outer transaction. [Opaque handles](archive/ACTIVE_RECORD.md) still fail registration. |
| Callback panic triggers a database rollback after commit | No rollback reached PostgreSQL. [The pgx tracer](../record/pg/transaction_test.go) stays armed because pgx rejects the closed handle locally. [SQLite](../record/sqlite/transaction_test.go) also preserves the commit and stops later callbacks. |
| Test database leaks | [Isolation checks](../internal/testdb/postgres_test.go) reproduced an idle admin session and three abandoned databases. Fresh tests reconnect for cleanup. Failed resets and unpublished template build failures now drop their private databases. An uncertain publication result still requires inspection. A [frozen activity snapshot](../internal/testdb/postgres_test.go) reproduced a false termination failure when the inspector had exited. A fresh check accepts an empty database and rejects a replacement connection. Both cases passed 20 repetitions and mailbox passed the original external seed `1797430514348836000`. |
| Unused job functions | PostgreSQL reported five trigger functions with no attached triggers after installation. [The baseline test](../job/install_test.go) caught all five. Fresh installs omit them. The new rollback also removed the previous baseline in a disposable database. |
| SQLite worker failure outcomes | Committed resumptions now [return success with the triggering error on the event](../job/continuation_sqlite_test.go), matching [PostgreSQL](../job/continuation_test.go). [Failure tests](../job/recovery_sqlite_test.go) check stack traces, retry with a missing diagnostic and Solid Queue’s event-before-report order for dispatch and scheduling. |
| SQLite trim order | A covering index with descending positions made a single trim delete the newest tied message. [Retention tests](../cable/retention_test.go) now require topic and position order for ties. The default expiry index still covers the query without a temporary sort. [Solid Cable](https://github.com/rails/solid_cable/blob/bba76c2/app/jobs/solid_cable/trim_job.rb) limits eligible IDs without specifying this order. |
| Cable retention | Both engines retained 256 heads after trimming 256 session commands in batches of 17. Deleting empty heads in a test overlay made [both readers](../actioncable/retention_test.go) silently miss the next disconnect at cursor 1. Keep heads until Section 6 can prove safe retirement. [Invalid encryption settings](../cable/encryption_test.go) now fail on idle reads, subscription setup and empty batches. |
| Cache expiry and batching | [Expiry plans](../cache/expiry_plan_test.go) exercise 20,000 rows. Instrumented 64 cold keys on both engines produced 64 sequential claim/publish pairs. With 32 hits, 32 misses, one duplicate miss and [one lost lease](../cache/events_test.go), 31 of 32 publishes changed rows. PostgreSQL issued one read query, SQLite ran 65 local lookups in one transaction. Section 6 batching must preserve earlier successes on loader failure. |
| Database-backed fragments | A separate Go module [used the digest and typed cache](../web/README.md#database-backed-fragments) on both engines. Hits skipped rendering, a hostile value in another namespace stayed isolated, and cancellation and closed pools returned errors. The synchronous store cannot return these errors. The private cache interface did not block composition. |
| Zero durations can survive JSON omission | [Empty parts](../calendar/conversion_test.go) now omit the field after arithmetic, ISO parsing or JSON decoding. A day minus 24 hours remains observable across DST. |
| Base validation issues | [Message(nil)](../model/model_test.go) panicked. It now selects the first base issue using the same field convention as Has and HasCode. |
| Rails verifier keys | [Active Support comparison](../signed/key_generator_test.go) accepts the default 64-byte derivation and rejects 32 bytes for that token. The [guide](../signed/README.md) separates verifier and encryption key lengths. |
| CLI help and seeding | [Help](../cmd/grail/safety_test.go) returned errors and SQLite defaults reached generators before help handling. Help now succeeds without touching the app. [Both engines](../cmd/grail/seed_test.go) now accept migration directories on `db:seed --path` and refuse pending migrations there. |
| Mail routing and subjects | [Action Mailbox cases](../mailbox/routes_test.go) reproduced rejection of blank To or Cc and Windows-1252 names. ISO-8859-1 already worked. [Ruby Mail](../mailer/recipients_test.go) recovers a folded 960-byte subject exactly. |
| SMTP diagnostics | A [421 greeting](../mailer/smtp_test.go) looked like missing SMTPUTF8. Go's extension lookup hides that failure. [Check Hello during setup](../mailer/README.md#smtp-submission) for an exact cause. Preserve [D77](archive/DECISIONS.md#d77-when-has-smtp-accepted-a-message) redaction. |
| Invalid reset configuration | Running `RESET_KEY=invalid GRAIL_ADDR=bad ./shop` after generating SQLite authentication reproduced a startup panic in `authenticationActions`. [Generated shop tests](../cmd/grail/boot_test.go) reproduced the panic on both engines. Routes now propagates a redacted startup error. Web and worker processes reject malformed and short keys. |
| Submitted versions can be ignored | Both upgraded shops preserved app edits and failed compilation on the new delete argument. Their old save path overwrote version 1 from a version 0 form. [Opt-in scaffolds](../cmd/grail/scaffold/model.tmpl) check the locked row before comparing values. Bypassing that check made [two Chromium sessions](../cmd/grail/testdata/scaffold.mjs) observe 303 instead of 409 on both engines. [Rails](https://github.com/rails/rails/blob/72fd525d9c01/activerecord/lib/active_record/locking/optimistic.rb) rejected stale submitted versions even with identical values but allowed omission. [The comparison](../cmd/grail/testdata/locking.rb) pins that difference. Grail requires the submitted version. |

## Review findings checked against the implementation

The audit ran `bin/verify full`, the [external setup](https://github.com/mbriggs/grail/blob/14d659ed/docs/archive/COVERAGE-HISTORY.md#work-remaining)
with Chromium and `GRAIL_VERIFY_ALL_EXTERNAL=1`, and `golangci-lint run ./...`.
All passed. The external run rejected skips. A separate
`GRAIL_FUZZTIME=1s bin/verify fuzz` smoke run exercised each discovered
target. That short run establishes discovery and execution only. Build
and template measurements above are from the linked experiments.

| Claim | Result and consequence |
| --- | --- |
| Response staging contradicts middleware | Reproduced on both 200 and 304. [Dispatch](../web/controller.go) now clones initial headers, freezes on first write and publishes only on success. This also preserves Del and repeated cookies without maintaining a header allowlist. |
| Return path loses an encoded backslash in search data | Reproduced and [fixed](../web/redirect_test.go). Keep path checks separate from query and fragment. Literal backslashes and control characters remain invalid. |
| Relay rejects a trusted HTTPS proxy and mail permits invalid UTF-8 bodies | Both reproduced and [fixed](https://github.com/mbriggs/grail/blob/14d659ed/docs/archive/COVERAGE-HISTORY.md#mail-boundaries). The public encoder retains the UTF-8 checks. Stockroom exercises the public relay behind a trusted proxy. |
| Fragment keys are portable after encoding the template digest | Encoding alone was insufficient. [Fragment keys](../internal/view/fragment.go) hash the caller key together with template sources, named binding types and an explicit revision. [Tests](../internal/view/fragment_test.go) distinguish same-named types. Applications must bump the revision for helper changes. |
| Earliest due time can replace the oldest eligible ID | Different ordering. If job 1 was scheduled for noon and job 2 was immediately due, both are eligible at 13:00. With no intervening poll, ID order picks 1 and due order picks 2. The [writer comparison](../examples/sqlite/README.md#claiming-from-a-backlog) retains ID order. |
| Two unwrap helpers are interchangeable | [Single](../internal/errtree/single.go) checks the whole chain. [Attempt](../internal/jobrun/attempt.go) must stop at the first matching wrapper, even when it contains multiple causes. Sharing traversal requires preserving both stopping rules. |
| Empty Accept behavior needs documenting | The [public guide](../web/README.md#response-formats) already distinguishes absent and empty fields. Keep this explicit contract in negotiation and route tests. |
| A green internal test means a workflow ships | The initial audit found checkboxes only in Campfire. The [generated shop](../cmd/grail/new_test.go) now exercises boolean submissions on both engines. |

## External review triage

These source checks compare the review of `c98b242` and `1cc7c4e` with
`cf7e11e`. The verification runs above belong to the earlier audit.
The [correctness pass](https://github.com/mbriggs/grail/blob/14d659ed/docs/archive/COVERAGE-HISTORY.md#correctness-pass) rechecked the
review against real applications and the current upstream checkouts.

| Finding | Evidence and next check |
| --- | --- |
| SQL builders accept invalid casts, lose date semantics or panic on missing operands | [Reproduced and fixed](https://github.com/mbriggs/grail/blob/14d659ed/docs/archive/COVERAGE-HISTORY.md#missing-operands-casts-and-date-expressions). Custom range subtypes retain schema identity. Typed nil pointers inside interfaces remain untested. |
| Stale payloads change a NULL field | [Reproduced for points and bit strings](https://github.com/mbriggs/grail/blob/14d659ed/docs/archive/COVERAGE-HISTORY.md#postgresql-null-payloads). Range comparisons already treat NULL correctly. |
| Sparse expiry walks live entries | [PostgreSQL probes both deadline indexes](https://github.com/mbriggs/grail/blob/14d659ed/docs/archive/COVERAGE-HISTORY.md#cache-expiration-and-listener-probes) and deletes sparse victims by ID. Overflow falls back to a FIFO scan. SQLite used both deadline indexes. |
| Saving a draft ignores its owner field | [Confirmed by design](https://github.com/mbriggs/grail/blob/14d659ed/docs/archive/COVERAGE-HISTORY.md#draft-ownership). The association supplies the key on insert under D6, as Rails does. Explicit assignment and persisted transfers fail. |
| SQLite should infer rollback from any deferred foreign key error | [Commit reply injection](https://github.com/mbriggs/grail/blob/14d659ed/docs/archive/COVERAGE-HISTORY.md#deferred-foreign-key-outcomes) showed a joined failure can carry code 787 after a successful commit. Require a single cause. Drivers without that code contract remain outside the proven rollback case. |
| Retracing an inverse should always fetch an unfiltered collection | [Live Rails comparison](https://github.com/mbriggs/grail/blob/14d659ed/docs/archive/COVERAGE-HISTORY.md#retracing-an-inverse) retained filtered membership and descending order. A different explicit inner scope really was lost in Grail. Grail now rejects that ambiguous request. |
| Schema restore commits before bookkeeping | [Reproduced and fixed](https://github.com/mbriggs/grail/blob/14d659ed/docs/archive/COVERAGE-HISTORY.md#atomic-schema-restore). Rails’ `postgresql_database_tasks.rb` and `postgresql_rake_test.rb` specify psql with ON_ERROR_STOP. Grail also groups the dump and target bookkeeping in one transaction. |
| PostgreSQL seed bypasses environment protection | [Reproduced and fixed on PostgreSQL](https://github.com/mbriggs/grail/blob/14d659ed/docs/archive/COVERAGE-HISTORY.md#seeding-under-the-migration-lock). Both engines now check pending migrations under the lock, following the pending check in Rails’ `activerecord/lib/active_record/railties/databases.rake`. Grail also checks the stored environment on ordinary seed. |
| Failed cache renewal leaves a claim behind | [Confirmed on both engines](https://github.com/mbriggs/grail/blob/14d659ed/docs/archive/COVERAGE-HISTORY.md#failed-cache-renewals). Active Support’s race condition tests retain the previous value after loader failure. Grail also coordinates cold misses and now releases the committed token on renewal failure. |
| CLI configuration and scaffold request tests | [Reproduced and fixed](https://github.com/mbriggs/grail/blob/14d659ed/docs/archive/COVERAGE-HISTORY.md#cli-configuration-and-generated-form-tests) for copy arguments, module setup, wildcard listen addresses and cookie ordering. Grail defaults to loopback in every environment. Rails’ server command defaults to all interfaces outside development. |
| The drop retry always races the check connection | [Real contention](https://github.com/mbriggs/grail/blob/14d659ed/docs/archive/COVERAGE-HISTORY.md#postgresql-database-drop-retries) produced 55006 and a successful retry after disconnect. The reported second failure did not reproduce. Rails’ PostgreSQL adapter uses WITH (FORCE) where available. Grail leaves clients connected and checks the stored environment before each attempt. |
| Authentication requires a literal web.Forms call | [Reproduced and fixed](https://github.com/mbriggs/grail/blob/14d659ed/docs/archive/COVERAGE-HISTORY.md#authentication-route-imports). The route editor preserves the application’s named Grail import. |
| SQLite always rejects adding a required reference | [Only reproduced with existing rows](https://github.com/mbriggs/grail/blob/14d659ed/docs/archive/COVERAGE-HISTORY.md#adding-required-sqlite-references). Rails generates null: false and rebuilds the SQLite table. The bundled engine accepts direct ADD COLUMN on an empty table. Existing rows need an [application backfill](../MIGRATIONS.md#required-references). |
| Private record helpers can collide with application declarations | [Confirmed](https://github.com/mbriggs/grail/blob/14d659ed/docs/archive/COVERAGE-HISTORY.md#record-package-declarations). Like Rails’ model generator class collision check, the CLI diagnoses an existing declaration before publishing files. It checks the actual generated names, so a prefix change is unnecessary. |
| An incompatible lock_version silently disables optimistic locking | [Confirmed](https://github.com/mbriggs/grail/blob/14d659ed/docs/archive/COVERAGE-HISTORY.md#optimistic-locking-diagnostics). Rails’ `locking_test.rb` covers touching a legacy NULL version. Grail requires a non-null counter for equality and increment. Generation warns and preserves the ordinary field, including unrelated enums. Legacy NULL handling remains a porting difference. |
| Non-catalog NULL casts suppress required values | [Confirmed on a citext domain](https://github.com/mbriggs/grail/blob/14d659ed/docs/archive/COVERAGE-HISTORY.md#typed-null-defaults). Active Record’s PostgreSQL adapter returns nil for unrecognized literals. Grail also needs to decide whether an insert can omit a Go zero value. Match the complete cast and preserve computed expressions. |
| Schema inspection fails in extended protocol modes | [Inspection](../schema/pg/schema.go) passes no arguments to the settings batch. In pgx v5.13.0, `Conn.exec` selects simple protocol in that case regardless of the configured default. [All five modes](https://github.com/mbriggs/grail/blob/14d659ed/docs/archive/COVERAGE-HISTORY.md#catalog-inspection) returned identical metadata on PostgreSQL. |
| SQLite may scramble composite keys or retain an inconsistent index predicate | [Reversing unordered scans](https://github.com/mbriggs/grail/blob/14d659ed/docs/archive/COVERAGE-HISTORY.md#catalog-inspection) preserved key order. Injecting inconsistent index metadata did expose a predicate without matching keys. Publish both only after validation. |
| One invalid batch member aborts the caller’s transaction | [Reproduced SQLSTATE 25P02](../job/batch_test.go). Solid Queue builds job attributes before inserting. Grail encodes a single member before COPY and keeps multi-row COPY streaming. Bulk errors still require rollback. |
| SQLite assigns a new time per batch row | [Both paths](https://github.com/mbriggs/grail/blob/14d659ed/docs/archive/COVERAGE-HISTORY.md#solid-cable-drain) shared one timestamp across topics, matching Solid Cable’s message model. Keep the single SQL statement. |
| A trim backlog delays shutdown | [Confirmed with virtual time](https://github.com/mbriggs/grail/blob/14d659ed/docs/archive/COVERAGE-HISTORY.md#solid-cable-drain). The first Close sets a shared maintenance deadline. All accepted writes still drain, and the first asynchronous failure remains observable. |
| Socket callbacks can panic outside stream recovery | [Confirmed at five callback sites and during cleanup](https://github.com/mbriggs/grail/blob/14d659ed/docs/archive/COVERAGE-HISTORY.md#action-cable-termination). The server requests no reconnect and joins the command reader after closing the transport. The Rails client checks the resulting reconnect policy. |
| A failed final write triggers another HTTP response | [Reproduced](../web/report_test.go). Like Rails Live, distinguish the committed response from a failed render. Grail reports the delivery error without trying to finish the HTML stream. |
| Canceled requests and nil middleware lose report data | [Request reports](../web/report_test.go) retain route and subscriber context without request cancellation. [A nil registration](../report/report_test.go) used to erase fields. It now leaves existing filters intact. A failing registered filter still clears fields. |
| A missing snapshot, fragment store or request panics | [Reproduced in direct renders](../internal/view/fragment_test.go). A missing dependency returns an error before rendering. [Standalone forms](../web/views_test.go) have no token and can only submit GET. |
| Invalid selections leak fields and partial edits reject checked boxes | [Reproduced](../params/params_test.go). Require explicit roots for unnamed and generic inputs. Rails emits the fallback before the checkbox. Grail accepts that precise pair for booleans and rejects other repeated scalars. [Multipart edits](../web/upload_test.go) also check file keys. |
| Invalid SQLite polling configuration fails silently | [Handler.Poll](../job/selection_sqlite.go) checks the database, queue name, handler and retry settings. [Invalid retries](../job/transaction_sqlite_test.go) fail at registration with an error and no runnable poller. |
| Cancellation waiting for a SQLite writer consumes an attempt | [Reproduced after a busy BEGIN](../job/cancel_sqlite_test.go). Like Solid Queue’s claimed execution release, an unused claim returns to the queue. Grail checks token and deadline and restores the attempt count. A failed release still depends on expiry. |
| Relay errors and exhausted handlers fail silently | [Reproduced for database errors, handler failures and panics](../mailbox/report_test.go). Rails propagates unhandled failures. Grail consumes the job on terminal failure and reports after confirmed commit. Keep potentially sensitive error text out of receipt storage. |
| Default app reports disappear | [Direct HTTP reports](../web/report_test.go) were silent. The mux fallback now omits application fields. [Campfire](../examples/campfire/cmd/worker/report_test.go) and [generated reset workers](../cmd/grail/boot_test.go) now log terminal failures with job identity. |
| Fitting thumbnails drops a pixel | [Confirmed truncation on the shorter axis](https://github.com/mbriggs/grail/blob/14d659ed/docs/archive/COVERAGE-HISTORY.md#jpeg-orientation). The reported 28-pixel long axis stayed at 29 on this build. Clamp before multiplying and round the other dimension to the nearest pixel. SQLite regenerates cached previews on demand. |
| Concurrent direct uploads can exhaust memory | [Reproduced unbounded admission](../examples/sqlite/photos_test.go). Rails DiskService checks integrity on upload. The SQLite example also decodes before publication, so uploads and uncached previews share two slots per process. No process memory ceiling is implied. |
| Rich text changes on edit | [Confirmed for removed elements and nested list items](../richtext/edit_test.go). Compare Action Text against the saved fragment, since removing comments can join text nodes. Keep Grail’s extra cell separators between cells only. [Slot labels](../richtext/slot_test.go) follow text-node trimming. |
| MIME metadata and capture rollback | [Confirmed](../mailer/message_test.go) acceptance of Unicode message IDs, dot filenames and nested message types, plus rejection of calendar parameters. Use ASCII IDs and Base64 leaf parts. [Capture](../mailer/capture_test.go) writes SQL NULL for an empty file list. Existing rich rows still block downgrade. |
| Missing date controls and count-only fuzz verification | [Date controls](https://github.com/mbriggs/grail/blob/14d659ed/docs/archive/COVERAGE-HISTORY.md#calendar-date-controls) now have application coverage. [The runner](../bin/verify) also checks for positive fuzz executions. Neither needs a second implementation. |
