# Campfire feature review

This audit records the [side-by-side comparison](../archive/roadmap.md#compare-both-campfire-applications)
of workflows covered by the [browser checks](../archive/COVERAGE-HISTORY.md#campfire-case-inventory).
The [Go design pass](../archive/roadmap.md#design-grail-on-its-own-merits) follows
the comparison and precedes the [fresh review](../archive/roadmap.md#fresh-independent-review).
Each row asks what an author must coordinate to make one change.
Controller names refer to `app/controllers` and helper names to `app/helpers`. Read
Rails paths under `../once-campfire` at `8a58768a38d3` and Go paths under
[examples/campfire](../../examples/campfire). The case maps link the
[boot, library, channel and application tests](../../examples/campfire/testdata).

For each change, ask why an author needs this much code and why the
whole feature takes this many decisions, declarations, files and concepts.
**Which problems will every Grail application encounter, and which should
disappear into Grail itself?** Check both the work common to every app
and the work common to every user of a particular feature. For example,
few apps have bot routes, but every app with overlapping routes needs a
consistent answer when the method is wrong.

| Recurring work | What Grail should handle | What varies by application |
| --- | --- | --- |
| Boot, jobs and recovery | Shutdown, checkpoints, scheduling and retry mechanics | Process isolation, recovery commands and which deliveries can safely repeat |
| Registration, sign-in and account changes | Form binding, upload parsing, cookie handling and rate counters | Which fields to accept, when to challenge and whose attempts to count |
| Routing, rendering and editing | Path construction, template checks, fragment invalidation and response handling | Public URLs, shared card content and how the composer reconciles a lost reply |
| Live delivery | Subscription order, session rechecks and transactional batch publication | Room access, presence lifetime and who needs a sidebar refresh |
| Change a set of recipients | Collect the IDs returned by a write in the same transaction | Who gains access, who loses it and whether to disconnect a session |
| Pick several people in a form | Parse repeated IDs with [FormIDs](../../web/upload.go). The browser already tracks selected fields through `FormData`. | Ping and boosts share keyboard navigation and request cancellation in [combobox.js](../../examples/campfire/web/assets/combobox.js). Ping waits for a name and excludes selected people. Boosts look up emoji at the caret and replace part of a message. |
| Browser tests | Request and form helpers that work across test runners | Browser launch options, device requirements and which worker delivers a test message |
| Search, mentions and media | Binding queries, verifying references, parsing markup and decoding files | Searchable text, visible identities, retention and attachment limits |
| Bot commands | Run access filters, build absolute URLs and encode JSON responses | Which credentials to accept, who may post, how to interpret the body and which fields a bot sees |
| Resume an import | Fence job attempts and roll back related writes together | Which source IDs identify the same person, what commits together and when a missing ID is acceptable |

Use a second application to check a proposed simplification. If it still
has to know the same ordering rule or repeat the same declarations, the
work has only moved. Include workers that never start an HTTP server when
checking changes to a public URL.

For each feature, name the code another app could delete if Grail handled
the common work. Check whether the browser, Go or an existing Grail API
already does it. If a rule stays in the app, identify the choice that would
change in another app. Reopen the decision when a second app repeats the
same workaround.

## Tracked files

The two Git inventories at `8a58768a38d3` and `af6c3fc6` contain 972 and
792 paths. Each path counts once, including generated files, licenses and
fixtures. Go tests stay with their packages. Use these groups to check for
missed workflows when the inventories change.

| Review area | Rails Campfire | Grail Campfire |
| --- | --- | --- |
| Data and jobs | 77 in `app/{models,validators,jobs,mailers}` | 123 in `accounts`, `chat`, `imports`, `opengraph` |
| Requests and delivery | 218 in `app/{channels,controllers,helpers,views}` and `public` | 225 in `public` and `web` outside assets and testdata |
| Browser runtime | 315 in `app/{assets,javascript}` and `vendor` | 218 in `web/assets` |
| Schema and history | 23 in `db` | 62 in `db` |
| Cases and workloads | 212 in `test` and `bench` | 124 in `testdata` and `web/testdata` |
| Boot, operations and repository support | 127 at root and in `.github`, `bin`, `config`, `docs`, `hooks`, `lib`, `log`, `script`, `tmp` | 40 at root and in `bin`, `cmd`, `internal` |

Three differences matter when checking files without direct counterparts.

- Rails ships 59 MP3s. All 56 names in `Sound::BUILTIN` match the Go files
  byte for byte. The other three (`incoming`, `mario_coin`, `maybe`) have no
  play command. [TestMessageSounds](../../examples/campfire/web/sounds_test.go)
  checks the composer and rendered messages against the playable files.
- Rails [repairs variants and purges old portraits](../../examples/campfire/testdata/grail_variant_repair_test.rb).
  Grail stores prepared avatars, logos and emoji at upload. Only message
  images retain originals for [later repair](../../examples/campfire/chat/repair_test.go).
  A lost portrait needs a new upload.
- Rails packages a process monitor, Redis and image publishing. Grail runs
  separate [HTTP](../../examples/campfire/main.go) and [worker](../../examples/campfire/cmd/worker/main.go)
  processes over SQLite. The operator chooses the supervisor, proxy and
  distribution method. The backup and recovery checks below cover the data
  each process needs.

## Running the application

| Change | Rails Campfire | Grail cost and decision |
| --- | --- | --- |
| Try a second device | Once’s `bin/dev --tailscale` starts and stops a private HTTPS proxy. Action Cable compares the request origin to the public scheme and host. | [Campfire](../../examples/campfire/README.md#try-campfire-on-a-phone) uses Grail’s proxy and socket checks. The operator chooses the proxy and its lifecycle. Chromium through a loopback TLS reverse proxy verified a secure host-only session, the public invitation origin and three live posts. The browser accepted a test certificate. This leaves trust on a physical phone and the Tailscale integration unverified. |
| Measure room and search reads | `bench/response_contract.rb` checks complete pages and exact message IDs against the seed before accepting HTTP timings. | [Go benchmarks](../../examples/campfire/web/searches_test.go) now check every window, including warmup, since a duplicated card could pass the old count. The fixture creates consecutive IDs. Only the mixed room read can move by up to two posts per round. These in-process timings include validation and exclude network and proxy costs. |
| Try a busy room | Once’s `script/dev/populate` resets the database and inserts history without callbacks. `script/dev/flood-room` creates and broadcasts each new message. | [One command](../../examples/campfire/README.md#try-a-busy-room-locally) uses Go’s exclusive file creation and Grail’s migration runner. Campfire chooses the sample membership graph and reindexes silent history. Live posts reuse `Draft.Publish`, including membership checks, rendering and delivery. A shop would choose different data and side effects. [TestDemo](../../examples/campfire/cmd/demo/main_test.go) checks both paths. A Rails rollback probe confirmed duplicate room and membership inserts preserve existing rows and bulk history enqueues no jobs. Chromium showed a reader the hundredth seeded message and three live posts without reloading. |
| Start with two readers in a room | Once loads users from fixtures and Rails reuses them across transactional tests. | [Campfire](../../examples/campfire/web/browser_test.go) chooses the users, credentials and room. Any SQLite app testing committed work needs independent copies. [SQLiteFixture](../../testdb/README.md#reuse-a-sqlite-starting-state) handles checkpointing, copying and cleanup. Tests of registration and expiry can still start fresh. |
| Submit a form in a request test | Rails Campfire disables forgery protection in `config/environments/test.rb`. Action Dispatch keeps cookies per integration session. | [webtest](../../web/webtest/README.md) keeps cookies and reads the token from the requested page. `client.GetToken(path)` replaces nested calls at 93 Campfire test and benchmark sites. The test still chooses which form to use and when to reuse an old token. The generated login test keeps its pre-login token to check rejection after sign-in. |
| Check the cost of loading a page | `test/models/message_test.rb` uses Active Record’s `assert_no_queries` after preloading. Rails counts notifications inside a block. | [Campfire](../../examples/campfire/chat/history_test.go) and [Inventory](../../examples/sqlite/stock_test.go) pass a [measured pool](../../testdb/README.md) to the code under test. Seven more Campfire checks dropped their custom counter. Only tests that schedule a competing write or examine a particular query plan still intercept chat reads. |
| Add a browser scenario | `test/application_system_test_case.rb` configures Selenium once through Rails `ActionDispatch::SystemTestCase.driven_by` | [Campfire’s test helper](../../examples/campfire/testdata/browser.mjs) resolves Playwright and selects the browser for web and worker tests. [signedInPage](../../examples/campfire/web/testdata/actions.mjs) creates an isolated context with Campfire’s session cookie. The script owns cleanup. Search needs the back-forward cache and push needs a notification setting. Keep those options with the scenarios. Applications using other drivers need neither Node nor this repository’s test environment. |
| Choose a database | Once’s `config/database.yml` selects a separate file for development, test, production and performance. Active Record resolves the environment before opening it. | [The launcher and binaries](../../cmd/grail/README.md#scaffold-fields-and-routes) agree on the environment’s file. Apps choose a volume or a custom location once through `GRAIL_SQLITE_PATH`. [D142](../archive/DECISIONS.md#d142-select-the-sqlite-file-by-environment) records the production boot regression. |
| Choose a listening address | Once binds Puma to all interfaces on `PORT`. Rails’ [server command](https://github.com/rails/rails/blob/72fd525d9c012ecfe8177eeeb7988000a7cd873b/railties/lib/rails/commands/server/server_command.rb) gives flags precedence over the environment and defaults to localhost in development. | [Serve](../../web/README.md#listen-for-requests) handles the environment and loopback fallback for generated apps, Campfire and Stockroom, including direct binary starts. Stockroom sets its own address override. Campfire chooses transfer timeouts. [TestListenAddress](../../web/server_test.go) caught reversing precedence and binding all interfaces by default. |
| Stop the development server | Once’s `bin/boot` stops the app processes before Redis. Its terminal interrupt test passed 14 assertions. | [Campfire](../../examples/campfire/bin/grail) uses the generated SQLite launcher unchanged. With `go run`, both children drained but Ctrl-C returned 1. With `go tool grail` the same proxy and worker trial returned 0. [TestServerGroup](../../cmd/grail/server_test.go) checks both drain reports and the launcher exit. No app needs its own signal forwarding script. |
| Start HTTP and workers, then recover a backup | `bin/boot`, `config/database.yml`, `lib/rails_ext/sqlite_wal_checkpoint.rb` | `main.go` and `cmd/worker` both call `internal/boot.Database`. Keep file selection and migration checks there. The CLI owns process shutdown and the SQLite adapter owns checkpoints. |
| Take a live backup | `script/admin/prepare-backup` opens SQLite through Room. Rails’ `SQLiteDatabaseTasks.structure_dump` copies only the schema. | [Campfire](../../examples/campfire/backup_test.go) and [a generated shop](../../cmd/grail/new_test.go) run `bin/grail db:backup NEW_FILE`. Grail opens a separate read-only connection and publishes the snapshot. Operators choose storage and reconcile deliveries after restoring queued work. |
| Open a SQLite file | Once’s `config/database.yml` selects background checkpoints. Active Record’s SQLite adapter sets a 64 MiB retained journal limit, confirmed on a live Once connection. | [Inventory](../../examples/sqlite/products.go) and its label cache repeated the driver settings and missed the limit. [TestProductFile](../../examples/sqlite/products_test.go) read −1 before switching to `sqlite.Open`. Grail sets connection defaults for both checkpoint modes. [Campfire](../../examples/campfire/internal/boot/database.go) opts into background checkpoints. Inventory keeps SQLite’s automatic checkpoints. |
| Start against a migrated database | Rails checks pending migrations through `ActiveRecord::Migration`. Campfire also runs `Room::MessagesCount.ensure!` | Campfire and [generated shops](../../cmd/grail/scaffold/database.tmpl) call `migrate.CheckedSQLitePath` before opening the pool. Each app supplies its path and embedded files. Grail checks those and the checkout together. The app still chooses its checkpoint policy. |
| Reinstall jobs and broadcasts | Campfire uses Resque. Solid Queue installs a separate schema. Rails tests ordered copies from two sources in `migration_test.rb` | Apps choose the packages. Grail takes the engine from the launcher or flag and checks all names and timestamps together. A late cable conflict used to leave 5 PostgreSQL or 14 SQLite job files behind. [Reinstall tests](../../cmd/grail/install_test.go) compare every filename and byte in Campfire and Inventory. Ignoring the launcher added a PostgreSQL baseline to Campfire. |
| Allow longer uploads and downloads | The Once Dockerfile raises Thruster’s read and write limits to 300 seconds. | [Campfire](../../examples/campfire/main.go) reads the three Thruster timeout settings. The port previously stopped reads at 30 seconds and left writes unbounded. A running binary closed idle connections at one second and waited past that point for a delayed form with a five-second read limit. Keep the environment names and defaults here. Grail already takes a native HTTP server and Stockroom sets only the header timeout. |
| Restart a web process | Rails reads `secret_key_base` from configuration or credentials and supplies a shared key generator to Action Dispatch. Rails Campfire calls `Rails.application.message_verifier` for email verification. | Grail owns key derivation, cookie encoding and purpose checks. [Campfire](../../examples/campfire/internal/boot/keys.go) requires a stable production secret. [Restart tests](../../examples/campfire/web/restart_test.go) cover pending notices and reconnects. [Stockroom](../../examples/store/main.go) also accepts a fallback secret during rotation. Keep the choice of secret source and rotation window in the app. |
| Repair a lost counter trigger | `lib/tasks/room_messages_count.rake` hooks both Active Record schema loading and migration because prepare calls the tasks directly. | Every SQLite app needs its triggers restored before seeds. Grail preserves them in SQL snapshots. Only Campfire knows which counts to rebuild after a table replacement. Both processes call the same boot check. `db/counts.go` reuses the migration SQL and rechecks under the writer lock (D118). |
| Reset a password without mail | `script/admin/reset-password` | `cmd/reset-password` reads the new password from stdin. The accounts package owns credential and session changes. Keep this separate from HTTP and outbox setup so an operator can recover either one. |
| Log a worker failure | Rails Active Job and Solid Queue install log subscribers at startup. Campfire uses Resque in production. | `job.WithLogging` connects events and reports and selects job fields. Campfire adds `webhook_failure`, Stockroom adds `receipt_id` and the generated password worker needs no extra fields. |
| Size the default worker | Evaluating Puma’s default with 1, 2, 3, 4, 5 and 12 available CPUs gave 1, 1, 2, 2, 3 and 6. The Resque pool kept one transcoder. | [Worker](../../examples/campfire/cmd/worker/main.go) uses Go’s parallelism and accepts a positive 16-bit count of goroutines. With `JOB_CONCURRENCY=3`, the live SQLite registration used to show one. [TestWorkerReport](../../examples/campfire/cmd/worker/report_test.go) now sees three, checks the other slots stay single and verifies cleanup after SIGTERM. |
| Isolate a slow job or retry a failed import | `config/resque-pool.yml`, `app/jobs`, `app/models/import/writer.rb` | Register the poll in `cmd/worker/main.go`. Imports, webhooks and transcoding each get a process entry. Keep retry identity and progress in `chat/import_job.go`, format parsing in `imports`. A new archive format should leave the worker and controller unchanged. |
| Move the archive upload | `accounts/imports/new.html.erb` uses `account_imports_path` with Active Storage direct upload. `Accounts::ImportsController` permits the export. | [Campfire](../../examples/campfire/web/routes.go) declares `importResource` once. The upload form, account link, size exception, progress redirects and retry use that declaration. Grail applies the [stream limit](../../web/README.md) and checks CSRF. Campfire checks the administrator and active import before taking a shared upload slot and reading bytes. A second shop used a finite PUT budget for catalog items (D137). |
| Show import progress | `accounts/imports/show.html.erb` calls Action View’s `pluralize`. Rails rendered “Reading the export…”, “0 of 1 room done” and “1 of 2 rooms done”. | Every app displaying counts needs comparisons. Grail checks integer literals at view load. [Campfire](../../examples/campfire/web/views/account/imports/show.html.grail) owns the wording and [Stockroom](../../examples/store/web/views/products/_stock.html.grail) the low-stock cutoff. Both now change one partial or page without maintaining a controller helper. [Import progress](../../examples/campfire/web/imports_test.go) and [stock status](../../examples/store/web/controllers/view_test.go) check the boundaries. |
| Replay an export | `Import::Origin.find_or_create` keeps the source key and local record together in one transaction. | Grail runs the transaction and redelivers interrupted jobs. Campfire must also recognize a second upload with a new job ID. It maps source identities to people, rooms and messages, including separate posts for attachments. Check authors and boosters after replay because matching row counts alone can hide attribution errors. |
| Change room cleanup or banned-content removal | `app/jobs/room/destroy_job.rb`, `remove_banned_content_job.rb` | `chat/destroy_room.go` and `chat/moderation.go` own different deletion policies. Only removal that leaves a live room needs the worker’s shared message renderer. Avoid a second set of worker templates. |
| Show a development tool on the profile | `users/profiles/show.html.erb` checks `Rails.env.development?`. The subscription routes exist in every environment. | [Route setup](../../examples/campfire/web/routes.go) passes one boolean to the profile. Grail supplies typed view fields and the path helper. Campfire decides whether to advertise the tools. Gating the route instead would break browser registration. A Rails integration check confirmed the link only in development and direct access in all three environments. `TestProfilePushTools` also covers an unset environment and staging. |
| Remove or test a push subscription | `Users::PushSubscriptionsController` calls `destroy_by` on the current user’s subscriptions. Its test notification controller calls `find` on the same association. | Every app needs to preserve a query’s scope across reads and writes. Grail’s `Take` and `DeleteAll` already do. [Device](../../examples/campfire/accounts/push.go) states the owner and device predicates once for removal, queuing a test and expiry. The worker rechecks the active device at delivery. A missing row means 404 for a test and success for removal. Only expiry checks the registration timestamp because a provider reply can arrive after the device registers again. Removing that check fails `TestDeviceExpiry`. |
| Rename a Turbo frame | Rails Campfire calls Action View’s `dom_id` with `:involvement` or `:edit` in the original and replacement markup. | A rename used to need three matching edits per frame. [Room notifications](../../examples/campfire/web/controllers/rooms/involvements_controller.go) and [message editing](../../examples/campfire/web/controllers/messages/messages_controller.go) now name each frame once. Both templates and `InFrame` use that helper. Grail checks the request header, varies the response and chooses the layout, including on failed edits. Campfire chooses which controls share a target. As in Rails, bump the card cache revision if a helper alone changes the markup. |
| Change room notifications | `Rooms::InvolvementsHelper` cycles the bell. `Rooms::InvolvementsController` broadcasts sidebar changes. | [Chat](../../examples/campfire/chat/involvement.go) uses one list per room type for the next choice and validation. Grail commits the preference and sidebar refresh together. Only visibility changes need that refresh. [Sibling tabs](../../examples/campfire/web/assets/frames.js) reload the matching bell through Grail’s frame response so an unsaved profile survives. |
| Dismiss notifications after a read | `Users::SidebarHelper` sends local presence and remote read events to `RoomNotificationsController`. A local event without a timestamp closes every notification for that room. | [Campfire](../../examples/campfire/web/assets/room.js) uses the server time before loading the page locally and the read transaction’s time remotely. A newer push can arrive while the room loads. The [browser scenario](../../examples/campfire/web/testdata/presence.mjs) checks the cutoff with Cable stalled. Grail delivers events. Only the app knows which posts the visit acknowledges. |
| Restore push after a password change | `PushSubscriptionSyncController` reads a session marker before posting. `Users::PushSubscriptionsController` rechecks the session under lock. | Grail handles [JSON and form parsing](../archive/DECISIONS.md#d116-how-does-a-write-accept-json-and-forms) and the transaction. Campfire removes subscriptions on password change, so [it registers an existing device again](../../examples/campfire/web/assets/push.js). In Chromium a blocked read skipped registration and a full store showed an error after HTTP 200. Both fault probes now post once on that page without an error. If the marker cannot persist, a later visit can repeat the request. [Accounts](../../examples/campfire/accounts/push.go) checks the session and deduplicates under the write lock. |
| Prompt for notifications | `rooms/involvements/_bell.html.erb` and `notifications_controller.js` pulse the bell until the first click in each display mode and expand a single visible help option. | Grail serves the icons and `webpush` handles delivery. Campfire chooses when to replace the bell with room preferences and which setup steps to offer. Room and profile templates share [installation steps](../../examples/campfire/web/views/shared/_install.html.grail). Both showed desktop controls on Edge for iPhone until the partial checked the device first. Rails detects Safari there. Grail keeps the Edge label. Rails Campfire loads application styles in its layout. Both Grail layouts now get the controls and display rules from [one partial](../../examples/campfire/web/views/shared/_appearance.html.grail). Grail handles cache validation. Campfire chooses the styles and their order. The [browser test](../../examples/campfire/web/testdata/bell.mjs) caught installed-app settings showing in an ordinary Chrome tab. Both it and the [Rails test](../../examples/campfire/testdata/grail_bell_test.rb) now see only the expanded Chrome instructions. The first-click checks simulate standalone JavaScript state. |
| Accept a new push service | `Push::Subscription` checks the URL and service list. `WebPush::Notification` resolves the host again before delivery. | [Campfire](../../examples/campfire/accounts/push.go) supplies five domains and a five-second lookup budget. [Send](../../webpush/send.go) rechecks the endpoint against that policy. Campfire and a generated shop can drop the separate worker lookup and address handoff. Reusing a warm connection after a failed lookup made `TestPinnedPush` record a second request. |
| Change push delivery or bot retries | `app/models/room/message_pusher.rb`, `app/jobs/bot/webhook_job.rb`, `lib/web_push` | `chat/notifications.go` and `chat/webhooks.go` choose recipients and retry outcomes. Campfire reports one failed device without retrying successful sends. [Stockroom](../../examples/store/inventory/mailer.go) returns a redacted transport error so the job can retry one letter. Grail can isolate a job failure. Only the app knows which recipients have already received a message. Grail classifies provider failures. Connection reuse and address checks belong to `webpush` and `publichttp`. No application pool or redirect policy per job. |
| Recover from a missing page or a server error | Action Dispatch’s `PublicExceptions` reads Campfire’s `public/404.html` and `500.html`. Live GETs returned the titles and home links. HEAD returned no body. | [ErrorPages](../../web/README.md#browser-error-pages) owns negotiation, routing misses and fallback. Campfire owns the art and home link. Chromium originally found no title. It now follows Go back to sign-in. A missing boosts table triggers the 500 page without publishing the private room or visit cookie. Explicit 422 forms keep their own responses. The [startup page](../../examples/campfire/public/502.html) runs at the proxy. With simulated 502s, both pages retried the original GET after ten seconds in Chromium. The port also passed with scripts blocked and reduced motion. |
| Add a script, change proxy trust or report a failed request | `app/controllers/concerns/inline_script_hashes.rb`, `lib/rails_ext/log_scrubbing_formatter.rb` | `web/routes.go` sets the script and proxy policy. Use the shared asset root and route-pattern reporting. Public assets stay outside session handling. Grail derives both the fingerprinted URL and the validator for the logical URL from the bytes. A deployment needs no application version counter. A new token-bearing route should require no new log scrubber. |

### Empty SQLite workers

Increasing worker concurrency multiplied empty claim writes. With an
uncommitted enqueue and zero busy timeout, both a single queue and
a selection returned `SQLITE_BUSY` after two calls. Solid Queue skips
`lock_candidates` work for an empty selection. Grail now checks the
ready index in the dispatch read. [Both polls](../../job/sqlite/selection_test.go)
return idle in one call and claim committed work on the next poll.
A leased row still goes to the writer. Filtering by deadline too early
broke `TestBusyAcknowledgement`. Skipping schedules or expired holders
broke `TestConcurrencySchedules` and `TestConcurrencyExpiry`.

No application, public API or generated code changed. The framework
grew 29 lines plus 55 test lines. On Go 1.27.5 arm64 the two queue
archives grew 13,584 bytes combined. Build time was unmeasured.
Median allocations and bytes from three 150-iteration runs of
`BenchmarkWorkerObservation` with observation off were 75/3,419 to
30/1,863 idle, 135/6,613 to 139/6,957 for plain delivery and
166/8,176 to 170/8,535 on handoff. The worker and queue suites passed
125 race tests including Rails, Solid Queue and Chromium. Inventory
passed 15 label and stock tests.

## Accounts and access

| Change | Rails Campfire | Grail cost and decision |
| --- | --- | --- |
| Add a browser to notification help | `ApplicationPlatform` interprets the request and the subscription partial parses the saved agent with `UserAgent`. | [ParseBrowser](../../web/browser.go) shares product detection with the compatibility check. [Campfire](../../examples/campfire/web/controllers/application_controller.go) picks instructions and fallback text. A saved subscription uses the registration agent. Modern Edge gets its own instructions despite advertising Chrome. Linux and ChromeOS use system names instead of X11 or a build number. |
| Nest a profile view | Action View maps `Users::ProfilesController` to `users/profiles/show`. | Campfire and generated shops embed the whole `web/views` tree once. Adding a namespace or handler requires no embed edit. Restricting the embed to one level broke `TestProfileStaging` on the missing profile page. |
| Change a profile without loading chat routes | Rails scopes profiles and avatars under `Users` and shares the application layout. | [Users tests](../../examples/campfire/web/controllers/users/profiles_controller_test.go) mount only the two controllers. They exercise the inherited session filter, shared layout, transfer and avatar links without importing the application router. Removing the session filter changed the guest response from 302 to 404 and failed the isolated test. Browser tests cover production routing. |
| Find the avatar actions | Rails keeps both in `users/avatars_controller.rb`. | [AvatarsController](../../examples/campfire/web/controllers/users/avatars_controller.go) now owns the bindings, show and destroy that used to span profiles and portraits. Under `web/controllers`, [lint](../../internal/lint/controller.go) checks the actual controller type, including inherited methods. In a generated shop an unsaved `StockController.Edit` in `helpers.go` produced a diagnostic naming `stock_controller.go`. Moving Campfire into those namespaces remains open. |
| Change the browser upgrade page | `AllowBrowser` uses Action Controller’s version check. `ApplicationPlatform#apple_messages?` chooses the preview title in `sessions/incompatible_browser`. | [Grail](../../web/browser.go) recognizes crawler comments and compares browser versions. [Campfire](../../examples/campfire/web/controllers/application_controller.go) supplies its minimums and the title for shared links. [Two live Rails policies](../../web/browser_rails_test.go) agree with Grail for 27 agents, including embedded browsers. Hardcoding the modern preset wrongly blocked Opera 104 in Campfire. The inherited filter needs a separate view set because it can halt an action without views. |
| Add a member action | `Users::PushSubscriptionsController` scopes removal to the signed-in user. Action Controller runs callbacks before the action reads `params[:id]`. | [WithID](../../web/resources.go) passes the ID after access filters. [Push subscriptions](../../examples/campfire/web/controllers/users/push_subscriptions_controller.go) and [People](../../examples/campfire/web/controllers/account/people_controller.go) use the same binding for responses and typed pages. A new action needs no change to a list of filters. Like `Accounts::BotsController`, [Bots](../../examples/campfire/web/controllers/account/bots_controller.go) separates new and edit. Both render one form. Only edit needs an ID. [Room forms](../../examples/campfire/web/controllers/rooms/room_forms_controller.go) keep a filter because malformed IDs redirect home with the same notice as a missing room. [Messages](../../examples/campfire/web/controllers/messages/messages_controller.go) builds a scoped reference before format negotiation so authorization and the eventual write use the same viewer, room and message. |
| Redirect with feedback | `AccountsController#update` supplies a notice or alert to `redirect_to`. Action Controller’s `Flash` extracts the message before redirecting. | [Stockroom](../../examples/store/web/controllers/products_controller.go) and [Campfire](../../examples/campfire/web/controllers/application_controller.go) both had to keep a cookie key in sync with Location. [FlashStore.Redirect](../../web/flash_store.go) derives the key and stages both headers. Take matches the current path. Stockroom uses a string and the default status. Campfire chooses an alert or notice, requests 302 and knows which room can finish a redirect through home. |
| Add a file to a settings form | `AccountsController#account_params` permits the logo and name together. Action Dispatch builds one parameter collection including uploads. | Every app must handle files submitted under scalar names, even on a form with no file input. [Bind](../../web/form.go) now checks both parts automatically in Stockroom and generated forms. [Campfire](../../examples/campfire/web/controllers/account/accounts_controller.go) rejects settings sent alongside a logo because its upload action saves only the logo. |
| Add a settings switch | `accounts/_setting.html.erb` submits the inverse value through a hidden field. Action View’s standard checkbox sends a hidden zero before a checked one. | [Grail](../../web/control.go) renders the standard pair for bound forms. Inventory, Stockroom and generated shops can delete the branches for each input kind. Campfire keeps its switch markup for automatic submission and keyboard focus after frame replacement. It uses the same parser to save only the submitted switch. |
| Edit only a bot’s avatar | `User::Bot#update_bot!` clears an omitted or blank webhook and assigns only the remaining submitted attributes. Rails requires a name in the browser but accepts an empty name in the model. | [BotEdit](../../examples/campfire/accounts/bots.go) uses the same optional name as a profile edit. The [controller](../../examples/campfire/web/controllers/account/bots_controller.go) no longer rereads the form or sets a separate `KeepName` flag. A nil name preserves the current value inside the transaction. Grail also rejects explicit blanks on the server. `TestBotPartialEdit` checks the name, webhook and avatar stay unchanged on rejection. `TestBotBlankWebhook` covers whitespace. |
| Add a signup field | Rails Campfire permits fields in `FirstRunsController` and `UsersController`. Action View’s `form_with` detects file controls. | First run and invitations share `accounts.Registration`, the [input policy](../../examples/campfire/web/controllers/authentication/registration_controller.go) and [signup card](../../examples/campfire/web/views/authentication/registration/show.html.grail). Grail’s `Submission` pairs the destination, method and token. The generated form partial handles uploads with `WithFiles()`. This removes Campfire’s second partial for signup, bots, photos and imports. A raw file input can live in any block, so the author marks the form once. See the [browser comparison](../archive/COVERAGE-HISTORY.md#controller-form-helpers). The two allowlists show where email is accepted. A verified address comes from the link. Signup, profile and bot forms embed [AvatarUpload](../../examples/campfire/web/controllers/user_input.go) so only one file declares the multipart field. Profile edits still check the attempt limit before processing an image. |
| Retry sign-in with two tabs open | Once’s `Authentication#request_authentication` and the Rails authentication generator save one URL per session. The form knows nothing about it. | [Campfire](../../examples/campfire/web/views/authentication/sessions/new.html.grail) and [generated apps](../../cmd/grail/scaffold/sign_in.html.tmpl) use [LoginSubmission](../../web/submission.go) in place of a POST and a handwritten hidden field. Grail carries each tab’s destination through retries. The app supplies its fallback. The generated browser test caught an invalid link losing its safe destination when Grail omitted the field. Campfire separately remembers where to return after an email or QR sign-in. |
| Change sign-in or session transfer | `app/controllers/concerns/authentication.rb`, `sessions_controller.rb`, `sessions/transfers_controller.rb` | `accounts/authentication.go` owns session lifetime. `web/controllers/application_controller.go` and `web/controllers/authentication/sessions_controller.go` handle browser state. Transfers check the password revision and recheck expiry after waiting for a writer. Test forwarded requests whenever the origin policy changes. |
| Add another shareable link | Rails Campfire passes a URL to `ClipboardHelper` and `Users::ProfilesHelper`. Stimulus reads the payload from each button. | `shared/share` renders one read-only value. Copy and Share use the field in their own group, so changing an ID or moving a button leaves both intact. Bot commands reuse `shared/copy`. Grail checks the partial’s input. The browser provides both APIs. Campfire chooses which links to offer, their privacy warning and how to fall back to manual copying. |
| Move password recovery | Action Dispatch builds named helpers from `config/routes.rb` in `RouteSet`. Mailers and views use the same names. | One declaration moves the form, redirects and mailed links under another parent. Campfire passes `paths.PasswordResets` to the root router. Grail generates `PasswordResetPath` for shops and shares it with the worker. Keep the shop's PATCH-only update explicit. Campfire accepts both PUT and PATCH. Neither worker constructs a router. |
| Move invitations and email verification | `UsersMailer`, the invite partial and both controllers use Action Dispatch’s named join helpers. | Changing the routes alone broke the settings link, redirect and QR cache policy. With [shared paths](../../examples/campfire/internal/paths/session.go), moving to `/team/invitations/{code}/confirm_address` passed all three tests, including the worker’s link and form retry. Campfire decides when a link grants access and its QR image must stay private. Every app mailing links needs to build paths without booting a server. |
| Rotate an invitation | Rails routes `account/join_code` to `Accounts::JoinCodesController#create`. | Previously `Account.Reset` occupied the settings controller’s Create slot and the root router split its actions. [JoinCodesController](../../examples/campfire/web/controllers/account/join_codes_controller.go) owns the route’s only action and its administrator filter. The [isolated test](../../examples/campfire/web/controllers/account/join_codes_controller_test.go) submits as both a member and an administrator with valid CSRF tokens. The domain rechecks authority at the write. |
| Hand off administration | `accounts/users_controller.rb` runs `ensure_can_administer` before looking up the user. Its tests allow self-removal and forbid member writes. | Every protected action needs a rejected request to stop before lookup. [Grail’s filters](../../web/filters.go) do that for both the [generated login redirect](../../cmd/grail/scaffold/sessions.tmpl) and [Campfire’s 403](../../examples/campfire/web/controllers/account/people_controller.go). Campfire rechecks authority inside [Administer](../../examples/campfire/accounts/moderation.go) because another administrator can demote the caller during the request. Only Campfire requires one active administrator to remain after removal or demotion. |
| Configure links for outgoing mail | Campfire’s `EmailSettings` supplies Action Mailer’s `default_url_options`. | The worker rejected ONCE’s sender before the fix. It now reads `MAILER_FROM_ADDRESS` and `BASE_URL` directly. Live Ruby and Go kept port 8443, used the first `TLS_DOMAIN` for a blank URL and rejected a malformed override. Only Campfire knows that domain list. Both Campfire and generated shops use Grail’s `HTTPSOrigin`. Grail requires HTTPS for recovery links even where Rails accepts HTTP. |
| Send mail from a named mailbox | Rails Campfire configures Action Mailer’s defaults once. `UsersMailer` and `PasswordsMailer` supply recipient and subject. | [Campfire](../../examples/campfire/accounts/account_mailer.go) and [generated shops](../../cmd/grail/scaffold/password_mailer.tmpl) repeated the From, recipient slice and ID assembly. [Stockroom](../../examples/store/inventory/mailer.go) also split the raw address, retaining a trailing `>` in the reply domain. `ParseSender` now returns a sender whose `Message` does all three. The job supplies its stable local ID across retries. Only Stockroom needs a subscription token in Reply-To. |
| Change who can request a link | Once’s email verification and password reset controllers declare two `rate_limit` callbacks. Action Controller runs them in order and stops at the first refusal. | Grail’s `RateLimit` owns counting and expiry. Campfire shares the limits and refusal message. Keep the order visible. Verification checks the address before counting. Reset submissions also consume the IP quota, even when no email is sent. A combined mail filter would need exceptions for both. |
| Change verification or recovery mail | `app/mailers`, `users/email_verifications_controller.rb`, `sessions/password_resets_controller.rb` | Change copy in paired `accounts/account_mailer` views. `accounts/mail_links.go` owns expiry. `allowAttempt` and `allowMail` share thresholds but require distinct scopes. As in `lib/rails_ext/email_settings.rb`, one place decides whether mail is enabled. The web server and worker read `internal/settings.Load`. Only the worker opens delivery. Like Rails `UsersMailer`, issue the link at delivery so queue delay consumes none of its lifetime. Grail owns retry scheduling. Campfire chooses the lifetime and checks the invitation again. Rails checks queued mail with `assert_enqueued_email_with`. Two browser flows share `browserInbox` to run the worker and follow the delivered link without a test endpoint. |
| Return from a profile or directory entry | `ApplicationHelper#link_back` reads the referrer and falls back to the root | Both templates call `view.BackPath("/")`. A shop can choose `"/products"` and preserve a filtered list. Grail handles origin checks, missing or repeated headers and same-page loops. A fixed destination still takes an ordinary link. |
| Limit concurrent image uploads | `Users::ProfilesController` permits the avatar. `User::Avatar` selects immediate analysis and a square variant. Active Storage processes the upload in `Attachment#uploaded`. | Every app decoding photos needs a memory budget. The [shop](../../examples/guides/web/content/portrait.md#limit-portrait-uploads) sets `MaxUploads` and `MaxMultipartBytes` on its existing form handler. That removes a channel, cancellation handling and manual slot release while keeping the smaller limit on ordinary forms. [Campfire](../../examples/campfire/web/routes.go) shares one `UploadLimit` across forms, imports and bots. The app decides which requests compete and how many fit. Grail admits requests, signals overload and releases slots. |
| Edit a profile or avatar | `User::Avatar` defines one variant for uploaded and imported portraits. `Import::Avatar` checks who can receive one. | `accounts.PrepareAvatar` chooses the size and format once for signup, profiles, bots and imports. Grail handles decoding, fitting and encoding. The browser reports an invalid image. Chat downloads only pictures from the current export. [Accounts](../../examples/campfire/accounts/import.go) matches source IDs in one query and rechecks the mapping and eligibility when attaching each picture. Removing the local ID check attached a picture to the wrong account in TestImportAvatarOriginChanged. Changing the byte limit also updates the download and multipart limits. Every app serving cached portraits needs to invalidate the URL when the pixels change. Rails Campfire chooses the user timestamp in `config/routes.rb`. Grail signs the ID and builds the path. [Campfire](../../examples/campfire/accounts/avatar.go) chooses the photo version or a checksum of the name because it draws initials when the photo is absent. A photo-only version would miss a rename. Rails Campfire allows shared caches to serve portraits for 30 minutes. Grail’s Campfire checks the session before each reuse. TestPortrait covers private 304 responses and guest redirects with the same ETag. A [second browser session](../../examples/campfire/web/testdata/portrait-updates.mjs) sees the new portrait on an old message after a rename, upload, removal and replacement. |
| Change a password with a room open | Once’s `User#sign_out_all_sessions` disconnects after commit. Action Cable can reconnect. The composer marks a refused send as failed. | Grail’s `SessionCookie.Set` rotates CSRF for every app. Reconnecting does not refresh an open form. [Campfire](../../examples/campfire/web/assets/composer.js) told users to check the room but left a stale form in place. On 403 it now asks them to reload. The [browser test](../../examples/campfire/web/testdata/profile-password.mjs) checks the second device loses access and the draft survives without an automatic retry. Only Campfire knows how to reconcile that draft with its timeline. |
| Explain a rejected change | Once’s application layout shows an icon and clips the explanation for screen readers. Action Controller stores the message and leaves display to the app. | The [shared alert](../../examples/campfire/web/views/shared/_alert.html.grail) keeps the icon and displays the reason in the page. Chromium found clipped explanations after a stale profile edit, rejected logo and loss of room access. [Generated sign-in](../../cmd/grail/scaffold/sign_in.html.tmpl) already shows errors inline. Grail can supply that default without imposing Campfire’s animation on other apps. |
| Enable password recovery | Campfire’s password resets controller rejects requests when mail is disabled. | Previously the root router built the registration and session controller chains alongside rooms and uploads. [Authentication routes](../../examples/campfire/web/controllers/authentication/routes.go) now take the browser controller, mail settings and views. The [isolated test](../../examples/campfire/web/controllers/authentication/password_resets_controller_test.go) checks the link and route together. |
| Retry a password reset | Once shakes the panel on failure. Rails validates bcrypt passwords in bytes, while the browser counts UTF-16 code units. | Every form needs visible feedback. The [generated reset form](../../cmd/grail/scaffold/password_edit.html.tmpl) already renders an inline alert. [Campfire](../../examples/campfire/web/views/authentication/password_resets/show.html.grail) now does the same alongside its animation. The app chooses the wording and recovery path. [Chromium](../../examples/campfire/web/testdata/reset-retry.mjs) found the old explanation in a 1×1 pixel box and checks retry at 73 and 72 bytes with JavaScript disabled. |
| Restrict emoji uploads during an edit | Once checks the account rule before creation and the creator or admin rule before deletion. Rails runs the checks through separate action callbacks. | Grail runs the [filter](../../examples/campfire/web/controllers/account/custom_emojis_controller.go). [Campfire](../../examples/campfire/chat/emoji.go) checks again under the writer lock after decoding. A creator can still remove an older emoji. [Two browser sessions](../../examples/campfire/web/testdata/emoji-policy.mjs) exercise a stale form without JavaScript. The tests share a wait for Campfire’s settings page to replace the checkbox. Other apps may save without replacing the form. |
| Change an email address on one device | `Users::ProfilesController` supplies the challenge. `User#will_save_change_to_credentials?` compares the proposed values to the stored ones. | Grail binds optional fields and tracks changes for partial writes. [Campfire](../../examples/campfire/accounts/profile.go) requires the current password for a changed address, even when a stale form submits it alongside a bio. It keeps other devices signed in for an email change and signs them out for a password change. Another app could require email verification before accepting either edit. |
| Change the first room | `FirstRun.create!` creates the account, administrator, open room and membership in a transaction. | Grail handles the transaction and form parsing. Campfire reserves the singleton first in `accounts.SetUp` so only the winning request gets a session. The name, type, creator and initial membership are one application decision. The database enforces the links across packages. |
| Move account settings and every child route | Rails nests resources under `resource :account`. Action Dispatch supplies named links to the account forms, navigation and mail. | Moving only the parent left the public stylesheet at the old URL and returned 405. Replacing 38 literal URLs across 19 files cost 16 lines net, including eight [template helpers](../../examples/campfire/web/helpers/account_helper.go). One [account prefix](../../examples/campfire/internal/paths/account.go) now moves protected forms, public reads and worker links. Grail registers verbs, expands member IDs and checks template calls. Campfire selects the public reads and shares paths with chat and mail without starting a router. Changing only `paths.Account` to `workspace/settings` passed the browser, mail, push and emoji checks with updated test URLs. |
| Move the user directory | Rails generates named helpers in `RouteSet::NamedRouteCollection`. Campfire passes the sidebar and subscription URLs to the browser but hardcodes the profile shortcut in its manifest. | Moving just the routes broke portraits and push controls. [One prefix](../../examples/campfire/internal/paths/users.go) now moves the routes, worker links, manifest and browser requests. The views pass URLs to scripts as data attributes. Grail checks the helper calls and expands numeric IDs. Campfire chooses which links use a signed token, a public ID or `me`. Changing `paths.Users` to `directory/people` passed 21 HTTP and browser tests plus the mention and notification checks. |
| Show the installed version | `config/initializers/version.rb` uses Active Support’s `presence`. `VersionHeaders` and `VersionHelper` share the result. | The account footer was missing. The Rails helper and [Go test](../../examples/campfire/web/account_test.go) agree on escaping and blank values. A [shared partial](../../examples/campfire/web/views/shared/_version.html.grail) gives both pages the same badge. Campfire owns the release label and fallback order. Chromium checked both roles at 390 and 1280 pixels. |
| Move the account logo | Rails Campfire defines `fresh_account_logo` once with Action Dispatch’s `direct`. Layouts, mail and the manifest choose a size. | [Branding](../../examples/campfire/accounts/logo.go) builds both sizes from one [route](../../examples/campfire/internal/paths/account.go). Uploads use hex versions, but a test version containing `&size=` split the manifest query. Go escapes it once and Grail templates handle HTML. Moving the route to `/appearance/mark` in an overlay passed public reads, protected deletion, manifest, mail and push checks. Push keeps the unversioned icon without reading the account. These size and freshness choices belong to Campfire. |
| Replace a logo | `fresh_account_logo` versions both sizes with `Current.account.updated_at`. | Grail’s [PublicCache](../../web/content.go) sets an ETag for each response. Campfire gives both icons one URL version. [Moving one pixel](../../examples/campfire/accounts/logo_test.go) changed the 192px PNG alone, so hashing just the 512px PNG left the old icon cached. The version now covers both outputs. The public manifest needs one unfiltered [action](../../examples/campfire/web/routes.go). Removing the method table leaves the filter checks on logo deletion intact. |
| Open a settings panel from its icon | Once pairs the link in `accounts/edit.html.erb` with the destination using `view-transition-name`. Turbo’s `ViewTransitioner` started one transition to the bot directory in Chrome and none with reduced motion. | [Campfire’s shared head](../../examples/campfire/web/views/shared/_appearance.html.grail) opts into native same-origin transitions for ordinary navigation. Room and search layouts use the same rule so a visit across layouts can finish. Chromium dropped the incoming transition when the rule lived in an external stylesheet. [Browser coverage](../../examples/campfire/web/testdata/bots.mjs) checks both motion settings and the bot-specific names. The browser handles timing. Each app chooses which elements correspond across pages. A Grail helper would still need those names at both ends. |
| Open an installed app or switch rooms | Once’s `layouts/application.html.erb` opts into Apple standalone mode and same-origin transitions. Rails’ generated layout includes both mobile capability tags. | [One head partial](../../examples/campfire/web/views/shared/_appearance.html.grail) covers sign-in, settings and rooms. Campfire offers installation and opts specific room links into Turbo. Other apps may want browser navigation throughout. Keep those choices in the layout and preserve zoom. [TestAccountLogo](../../examples/campfire/web/logos_test.go) caught the missing metadata on all three screens. Native installation still needs a device check. |
| Add a personal page | Rails uses the controller path for view lookup and shares the application view paths. | The root router used to build profiles, avatars, subscriptions and the sidebar separately. [User routes](../../examples/campfire/web/controllers/users/routes.go) now mount these together in production and tests. [ApplicationController](../../examples/campfire/web/controllers/application_controller.go) takes the files once for all browser controllers. Each feature still chooses its typed page, fragment or stream and whether a public read bypasses form protection. |
| Add portraits to a query | Rails Campfire preloads avatar attachments in `Message.with_creator` and `with_boosts`. | Thirteen SQL sites had to pair the selected columns with two joins. [AvatarFields](../../examples/campfire/accounts/avatar.go) now supplies both lookups for user `u`. SQLite uses primary keys for the account key and each author’s version. Reading 40 posts from 1,000 by one author took 132 µs with joins and 133 µs with the projection (three-run medians, 1,307 allocations each). [TestBoosts](../../examples/campfire/chat/boosts_test.go) caught a fixed user ID substituted for the author. The account key and portrait version belong to Campfire. |
| Show the viewer’s portrait in the sidebar | `users/sidebars/show` calls `fresh_user_avatar_path(Current.user)`. The direct route versions the image by update time. | [Campfire](../../examples/campfire/chat/shared_rooms.go) fetches the viewer with the ping portraits in one query. It chooses who appears and reuses the profile’s URL after a photo change. Grail’s [RenderPrivate](../../web/views.go) derives the response validator from the rendered bytes, so adding a portrait requires no new cache key. [Chromium](../../examples/campfire/web/testdata/room.mjs) checks the initials after removing a photo. |
| Change browser appearance | `color_scheme_controller.js` restores a cookie on page changes | `web/assets/color-scheme.js` restores the choice on Turbo navigation, visibility changes and page restores. Keep the cookie values and theme colors together in Campfire. The browser can switch schemes without a profile write. |
| Rotate a phone with a display cutout | Rails Campfire pads its layout and moves controls into a wide right strip with `SafeAreaController`. | The port’s Search button extended 18px into a 34px bottom inset. [Room and search](../../examples/campfire/web/assets/room.css) share CSS offsets for the fixed composer and sidebar. The browser updates them on rotation. Campfire keeps controls inside the safe area and allows zoom. Rails and [Grail](../../examples/campfire/web/testdata/appearance.mjs) kept both forms inside emulated bounds at 390×844 and 844×390 with a cutout on either side. Physical keyboard checks remain open. |
| Override room styles | `layouts/application.html.erb` renders `custom_styles_link_tag` after the application stylesheets. | Grail collects a page and its partials’ styles with `view.Append("head")`. Campfire puts that section before the administrator’s stylesheet in both layouts. Chromium measured a 21.6px line height instead of the requested 27px when the room loaded its styles in the body. [The regression](../../examples/campfire/web/testdata/styles.mjs) checks the result in the room and search. |
| Move search and suggestions | Action Dispatch generates the helpers used in `searches/index.html.erb`, `rich_text_helper.rb`, `messages/boosts/new.html.erb` and `rooms/directs/new.html.erb`. | Moving the routes alone broke the search redirect, boosts and group pings. With [shared paths](../../examples/campfire/web/routes.go) and one [editor partial](../../examples/campfire/web/views/messages/_prompts.html.grail), changing two constants moved search to `/find/posts` and suggestions to `/suggest` in Chromium. This adds 25 lines but removes URL literals from three scripts. Grail checks partial inputs and escapes URLs. Campfire chooses the room and when to offer emoji. |
| Change directory visibility or autocomplete | `accounts/users_controller.rb`, `autocompletable/users_controller.rb`, `lib/rails_ext/sqlite_unicode_casefold.rb` | `accounts/people.go` owns directory scope. `web/controllers/autocomplete/users_controller.go` asks for suggestions in a particular room. Keep these distinct visibility checks. Changing Unicode matching should require no HTTP or SQLite connection setup. |
| Follow a JSON page link | Geared Pagination 1.2 merges the page number into the request URL. Its `Page#last?` checks equality. With one match, empty pages 2 and 3 linked to pages 3 and 4 in a live run. `Messages::ByBotsController` instead chooses a message cursor. | Grail handles query parsing and absolute URLs. [Suggestions](../../examples/campfire/web/controllers/autocomplete/users_controller.go) keep the filter and room and stop when no more matches exist. [Bot history](../../examples/campfire/web/controllers/bots/messages_controller.go) builds a fresh URL from the cursor and credential source. Copying the request URL could carry a path key forward even when the header won. Keep these choices explicit. Sharing the two header names would still leave both controllers choosing the count, URL and stopping rule. |
| Show a name containing markup | `autocompletable/users/_user.json.jbuilder` escapes names because `lib/autocomplete/renderer.js` interpolates them into HTML. | [Ping](../../examples/campfire/web/assets/ping.js) appends names as text. The [mention template](../../examples/campfire/web/views/autocomplete/users/index.html.grail) uses Grail’s contextual escaping. Send ordinary strings in JSON so users see their names rather than entity codes. [TestPingSuggestions](../../examples/campfire/web/room_people_test.go) checks the decoded name. |
| Choose several people for a Ping | `autocomplete_controller.js` waits 300 ms after typing. `Selection` reads the selected options and observes changes to render the buttons. | [The picker](../../examples/campfire/web/assets/ping.js) reads the submitted IDs through `FormData`. Each remove button contains its own hidden field. The browser removes both together. Grail parses the ID list. Campfire decides who to exclude and when to search. In Chromium, dismissing “jas” and typing “mary” went from seven fetch calls to one. The [browser check](../../examples/campfire/web/testdata/room-people.mjs) counts starts even if the browser cancels delivery. With Mary selected and Jason still loading, Chromium submitted Mary alone on Enter. Campfire now reserves Enter for a suggestion until the field is empty. |
| Open settings on a later member page | `AccountsController#edit` lists administrators above the members that Geared Pagination selects. `Accounts::UsersController#index` appends only members. | Grail parses the query once. Settings, the directory and suggestions share Campfire’s positive `PageNumber` check. [People](../../examples/campfire/accounts/people.go) reads both groups in one snapshot. The caller decides whether to include administrators because opening settings and appending to it need different rows at the same offset. |

The Rails account, logo and involvement tests passed (18 tests, 77
assertions). `TestSmallLogoVersion` failed on the old hash and passed
with both images covered. `TestAccountLogo`, `TestInvolvement` and
`TestInvolvementRace` passed. Chromium passed push registration, the bell and
profile memberships on retry. The profile run took 25.51 seconds under
the original 30-second limit. The cached card, edit and rollback tests
passed. Substituting the room frame helper in the editor template made
`TestMessageEditFrame` fail on the first GET.

Chromium passed presence, room selection, restart and group Pings.
Opening two other pages before checking the hidden tab could consume
its five-second grace period. The test now waits for the reconnect
checks to finish before opening them. Suggestion and paging tests passed.

The user directory change replaced 25 path literals at a net cost of
24 application lines. It added no framework API, generated code or
queries. In two 25-iteration runs of `BenchmarkMessagePages` against
`97261cb3`, the 40-message room grew by 87 bytes and from 3,329 to
3,405–3,406 allocations per request. Search grew by 54 bytes and from
2,673–2,674 to 2,722–2,724 allocations. The Go 1.27.3 arm64 binary grew
from 94,539,778 to 94,646,978 bytes with `-buildvcs=false`. Build time
remains unmeasured. The extra calls let the browser, server and worker
follow the same route change.

### Refreshing settings and avatars

Rails Campfire loads the account and directory in `AccountsController#edit`.
Turbo Rails selects a minimal layout after reading `Turbo-Frame`. Grail’s
`InFrame` does enough for [directory pagination](../../examples/campfire/web/controllers/account/people_controller.go).
For a switch, the costly part was loading and rendering 500 members.
[Edit](../../examples/campfire/web/controllers/account/accounts_controller.go)
now checks `c.WantsFrame("settings") && details.Admin` before loading
either the last room or the directory. The full page and the frame use
one partial. A generated SQLite shop used the same check to return a
stock count before listing products.

Against `353aad83`, a settings GET with 500 members dropped from four
queries to two, 755,328 response bytes to 2,904 and 86,352 allocations
to 460. A full visit still used four queries and about 86,300 allocations
(15 iterations each, Go 1.27.5 arm64). One optional method added nine net
framework lines and 27 test lines. The two Campfire changes added 14 Go
lines and one partial extracted from the page. Generated code is unchanged.
The web archive grew 6,272 bytes. The account and application web archives
combined shrank 31,852 bytes. Build time was unmeasured.

Chromium checked all 16 switch combinations, three directory pages and
navigation without JavaScript. A member requesting the settings frame
still receives the ordinary member page. Accepting repeated frame headers
broke both web tests. The Rails account suites passed 73 tests and 315 assertions.

Rails Campfire reloads memberships in `Users::ProfilesController#show`.
[Profile refreshes](../../examples/campfire/web/controllers/users/profiles_controller.go)
use the same early return for the avatar. Upload, rejection and removal
skip both memberships and the private transfer link. Chromium checked the
response and preserved unsaved edits. The Rails profile and avatar suites
passed 28 tests and 136 assertions. Against `a1051743`, the two-user
fixture went from four reads to two, 18,210 bytes to 1,015 and 1,783
allocations to 348 (100 iterations). The full page kept four reads.
Five extra controller lines and a shared partial required no framework
or generator changes. The two application archives shrank 167,880 bytes
combined. Build time was unmeasured.

### Worker links and route declarations

Rails derives named helpers from `RouteSet`. Journey escapes each segment.
The public path belongs to both processes. Only the server needs the
wildcard name and the list of allowed methods.

Renaming `code` to `invite` broke two Campfire tests with 404s. Renaming
`token` to `credential` redirected the shop’s valid emailed link. Campfire
now reads the code once in the invitation filter. Grail generates one
wildcard name for the shop’s edit and update actions. The two changes
cost two lines each. Both flows passed under race after moving to
`/team/invitations` and `/identity/reset`. Removing only the shop’s PATCH
registration changed the same form request from 303 to 404 without
regenerating bindings. See [D125](../archive/DECISIONS.md#d125-keep-route-exposure-in-executable-application-code).

A Go overlay tried a shared `route.Member` with a collection, parameter
name and methods for the pattern, path and edit link. Both flows passed.
It saved zero lines in Campfire and added one in the shop, plus 12 lines
in a new package. The shop still needed absolute patterns for ServeMux
and Campfire needed relative patterns for nested resources. Keep the
shared path constants and explicit method selection. Revisit if more
complex worker URLs require repeating segment order or escaping rules.

### Generating links without registering handlers

A Go overlay at `706e8889` tried reading existing resource declarations.
It replaced `RoomMessages(post.RoomID).Edit(post.ID)` with
`paths.EditMessage(post.RoomID, post.ID)` and the shop mailer's
`PasswordResetPath + "/" + token + "/edit"` with `EditPassword(token)`.
The trial emitted only Go string functions and a wildcard constant.
Workers needed no router. Rails generates these methods from the live
route set. The offline prototype understood only these declarations.
It supplied the room-to-message parent relationship, names and argument
types itself. A general generator would need to infer or request them.

| Change | Result |
| --- | --- |
| Move rooms under `/team`, move both reset collections and rename `token` to `credential` | After one generation step per app, Campfire's message links and reset mail and the SQLite shop's delivery, form and update passed. The expected log pattern also had to change. |
| Leave output stale | Both apps compiled. The message card and standalone page linked to the old editor. Both reset emails used the old path. Removing just the shop's PATCH registration still gave 404 immediately. |
| Compare with live Action Dispatch | All three nested URLs and eight segment values matched, including a literal `%2F`, slash, newline and Unicode. ServeMux captured the original values. The old raw reset concatenation matched just `x+y`. Actual mail tokens are already URL-safe. |

Campfire lost nine handwritten lines and gained seven functions and one
constant in 23 generated lines (986 bytes). The shop saved no lines and
gained two functions in seven lines (266 bytes). No framework code or
SQL changed. The Campfire paths archive grew from 36,556 to 47,842 bytes
on Go 1.27.5 arm64. Building a URL-safe reset link took one allocation
and 64 bytes either way. Concurrent builds precluded a timing comparison.
The generated functions contain no middleware or actions, so they saved no
[route lookups](#reading-the-route-map) in the original map.

Keep the segment escaping and a single wildcard name at registration
and extraction. The shop now uses `PasswordResetMember(token)` for both
the form and the email. No app needs a regeneration step for these links.

## Conversations

Room revocations and bot deliveries both need one ID per affected row.
Rails has `select_values` and pgx has `RowTo[T]`. Grail’s
[`sqlite.RowTo[T]`](../../record/sqlite/README.md#reading-custom-sql)
replaces the shared five-line decoder and the guide’s handwritten callback.
It rejects extra columns. A generated SQLite shop read ordered names and
collected deleted IDs inside a transaction. Campfire still chooses the
recipients and passes delivery IDs to `EnqueueAll`. A live `Webhook#payload`
check caught the internal direct-room label in the JSON. [TestWebhookDelivery](../../examples/campfire/chat/webhooks_test.go)
requires an explicit `null` there. Campfire owns that wire format.

Rails’ `Message::Pagination` gives bots and browsers the same page order.
[Bot history](../../examples/campfire/chat/bot_history.go) shares the cursor
query with browser history and requests one extra row to build the next link.
[Grail closes the results](../archive/DECISIONS.md#d144-close-sqlite-results-before-the-next-query)
before either path resolves attachments. Adding a field only changes the
projection and scan destinations. Inventory uses the same operation to
group gallery photos by token without another slice.

| Change | Rails Campfire | Grail cost and decision |
| --- | --- | --- |
| Render a card or broadcast during a template edit | Action View supplies the render context. Rails Campfire’s `Message::Broadcasts` can reuse the HTML from the response. | Every controller needs the same revision for the page, cards and broadcast. [Grail](../../web/views.go) accepts the controller directly and binds the revision before returning a callback. [Search](../../examples/campfire/web/controllers/searches_controller.go) supplies the card and cache key. [Messages](../../examples/campfire/web/controllers/messages/messages_controller.go) chooses the stream and passes the renderer into the write. Workers without a request take one snapshot for a batch. |
| Add a form to a cached read | `CachedResponses#cache_read_response` varies whole pages by session and encoding. Rails Campfire accepts same-origin writes without a token. | Grail renders the outer page on each read and supplies masked form tokens. Campfire chooses which message and search cards can be shared. Adding a viewer control outside those cards requires no cache key change. This costs queries on repeat visits ([measurements](builds.md#campfire-cutover)). Grail leaves response compression to deployment. |
| Keep a card fresh across a concurrent edit | `RecordCache` and `ResponseCache` check a SQLite observer before admitting old work. Action View adds the partial digest to each collection key. | Grail pins the database snapshot and includes the template tree in the fragment key. Campfire chooses which cards can be shared and keys them by the rendered inputs. An older render can finish last without replacing the current one. This avoids a dedicated connection, cache epochs and render locks ([D60](../archive/DECISIONS.md#d60-when-can-a-private-response-skip-rendering)). |
| Change a bot response | Rails’ `Messages::ByBotsController` and `Messages::Boosts::ByBotsController` inherit browser actions. | [Bot controllers](../../examples/campfire/web/controllers/bots/routes.go) own the JSON endpoints and share [inputs](../../examples/campfire/web/controllers/message_input.go) and [broadcast views](../../examples/campfire/web/helpers/message_helpers.go) with browser actions. [One test](../../examples/campfire/web/controllers/bots/messages_controller_test.go) covers all six actions without importing the browser app. The root web package lost 542 lines. Across packages the split added 54 production lines and three files, mostly imports and registration. Framework and generated code stayed unchanged. Query-count checks remain in the full app. Build and allocation costs are unmeasured. |
| Authorize a command before reading its body | `Messages::Boosts::ByBotsController#set_message` runs before `ensure_content_present`. Rails halts the callback chain on a response. A missing message returns 404 even for invalid UTF-8. | Every app needs a rejected request to stop before the action. Grail’s `Before` already does this. Campfire’s [shared filter](../../examples/campfire/web/controllers/bots/access_controller.go) checks the credential and then the scoped message in two queries. A member can boost someone else’s message but cannot edit it. Keep that distinction and the write-time recheck in chat. |
| Add a bot command that takes text | `RawRequestBody` reads literal UTF-8. The Rails API accepted a 22-character boost in a live request. | Both controllers share `readText`. A form decoder would change a literal plus sign. Campfire limits all boosts to 16 Unicode code points because the timeline renders every reaction inline. |
| Set a text limit | Action View passes the boost field’s `maxlength: 16` through to HTML. Chromium and WebKit both kept eight of 16 🔥 with that attribute. The temporary touch field repeated the same limit. | The existing [pattern](../../examples/campfire/web/views/boosts/new.html.grail) accepts all 16 and rejects a seventeenth, matching [chat](../../examples/campfire/chat/boosts.go). Removing both length limits also lets the user correct an overlong paste. Grail can validate UTF-8, but it cannot infer whether a field counts code points, bytes or complete emoji from a Go string. |
| Lose the connection during a microphone prompt | Rails Campfire disables the composer fieldset on `refresh-room:offline`. A live test of `audio_recorder_controller.js` granted permission after reconnect and recording started. | [Voice notes](../../examples/campfire/web/assets/recording.js) now use the same finish step for Send and offline. Campfire keeps an active clip as a draft and releases a late stream without recording. The browser controls permission. Campfire decides when a draft should survive. |
| Play a voice note | `Messages::AttachmentPresentation` supplies a native player. `audio_player_controller.js` upgrades it from one shared template. | The composer and posted files use one `campfire-audio` element in `audio.js`. The browser handles playback and seeking. Grail probes duration and serves byte ranges. Campfire decides when a draft can be replayed, where the controls fit and whether to offer Share. A shop serving a download needs none of this UI. |
| Change video playback support | `Message::Attachment` asks Active Storage for a poster. `Message::PlayableVideo` also probes codecs and runs ffmpeg. | Apps accepting video face the same probe, deadline, remux and conversion choices. Grail handles those in `storage/media.Prepare`. Campfire's `chat/media.go` checks that the original still belongs to the post, publishes the copy with the room update and keeps the original available for download. |
| Reuse an editor for creation and updates | `rooms/layouts/_form` calls `form_with model: room`. Once’s bot forms provide URLs. Action View picks the method. | Every resource editor has to pair a URL with the write method. [FormFor](../archive/DECISIONS.md#d143-give-bound-and-custom-editors-the-same-form-target) does that in Campfire, Stockroom and scaffolds. Campfire still chooses the room namespace and who can edit. |
| Filter people while creating a room | `rooms/{opens,closeds}_controller.rb` select active users. Both forms show search above 20. | `chat_directory` supplies active people. Both forms use `roomForm.FilterPeople` and `room-people.js`. Filtering hides rows without dropping checked names. Grail handles the repeated IDs with `web.FormIDs`. Campfire decides who belongs in the list and when to offer search. |
| Open a profile from room settings | Once’s `Users::AvatarsHelper#avatar_tag` links portraits to profiles and uses the name and bio as the title. | One [typed partial](../../examples/campfire/web/views/rooms/_portrait.html.grail) serves open rooms, closed rooms and pings. Grail checks the partial against its callers. Campfire chooses who has a link. Old pings retain inactive participants’ names and portraits but omit profile links and bios. The [snapshot test](../../examples/campfire/chat/room_settings_test.go) still counts five database calls including transaction boundaries. |
| Return a new bot message’s location | Rails’ `Messages::ByBotsController#create` uses the message created by `super` for the 201 Location header. | [BotMessage.Create](../../examples/campfire/chat/bot_message.go) returns the ID through the same transaction that renders and broadcasts the post. The renderer no longer captures an ID as a side effect. [TestBotMessageCommit](../../examples/campfire/chat/bots_test.go) forces a deferred constraint failure after rendering and checks that no ID escapes. |
| Add a verb to a bot endpoint | In `config/routes.rb`, browser messages precede bot messages. `Authentication` exempts bot credentials from forgery checks. | Campfire chooses the bot actions and authenticates them separately. [BrowserRoutes](../../web/README.md#resource-routes) checks all browser groups first, confines form overrides to those groups and combines allowed methods. [TestBotMessages](../../examples/campfire/web/bot_messages_test.go) caught a 404 on bot OPTIONS. Adding a verb now requires one action binding, with no change to middleware or overlap handling (D136). |
| Change the room URL | `config/routes.rb` supplies helpers to the sidebar, import quotes, `Webhook` and `Room::MessagePusher` | `internal/paths` shares the room and message segments with the router, push, webhooks and imports. One bot path builder serves commands, pagination and delivery. The extra file keeps background jobs independent of the web package. Templates call named helpers for the room and creation forms. A path change still needs a plan for links already sent or stored. |
| Retry an interrupted import | Rails Campfire’s `Import#claim` serializes workers and `Import::Origin` remembers records across retries. Active Job re-raises unexpected errors and Solid Queue records them. | Grail owns queue leases and preserves the failed operation in `RollbackError.OpErr`. [Campfire](../../examples/campfire/chat/import_job.go) commits each message separately, so it checks the current attempt in each write. Only a clean takeover can be ignored. [Losing a rollback reply](../../examples/campfire/chat/import_job_test.go) used to return success. `report.IsOnly` now preserves the failure for the worker while the replacement keeps its claim and archive. |
| Read a Slack or Discord export | `Import::Archive` unwraps one folder and bounds each read. Discord checks a 64 KiB preview. | Campfire owns export discovery, file limits and source IDs. [The reader](../../examples/campfire/imports/archive.go) opens ZIP entries over stored chunks with Go’s `io.ReaderAt`. [Foreign keys](../../examples/campfire/db/migrate/20261217000500_import_origins.sql) remove the source mapping when its destination disappears. A retry can then recreate that record. |
| Preserve formatting on import | `Import::Slack::Text` stops at the first style marker. `Import::Discord::Text` can look past it. Action Text turns an identified user into an attachment. | [Campfire](../../examples/campfire/imports/text.go) shares the paragraph and fragment parser across sources. Each export defines its own delimiters and identity lookup. Grail verifies the resulting signed slots and sanitizes the HTML. Four Slack regressions caught formatting across unrelated words. All 87,380 strings of length 1–8 over asterisk, letter a, space and period matched live Rails Campfire after the fix. |
| Fetch an exported attachment | `Import::Download` follows five redirects and treats a Slack sign-in page as a missing file. | [Imports](../../examples/campfire/imports/download.go) and [link previews](../../examples/campfire/opengraph/fetch.go) share Grail’s public address checks. The import accepts relative redirects and strips the referrer. Previews require absolute URLs. Grail’s `storage.SpoolUpload` handles temporary files and size limits even without a declared length. |
| Decide who joins an imported Discord channel | `Import::Discord#import_messages` returns the authors even when `Import::Writer` skips empty messages. | [Campfire](../../examples/campfire/chat/import_writer.go) grants membership before checking whether there is anything to display. Live Rails admitted a sticker author and ignored a join event. [The Go replay](../../examples/campfire/chat/import_test.go) missed that author twice before the fix. The rule belongs to Discord imports because Slack supplies a participant list. |
| Attribute imported reactions | `Import::Slack::People#author_of` can fall back to the importer. Both adapters resolve reactions separately by user ID before `Import::Writer#boost`. | [Campfire](../../examples/campfire/chat/import_writer.go) requires an ID for each person reacting. A missing ID used to credit the administrator and leave a completed message that blocked correction. [Both formats](../../examples/campfire/chat/import_test.go) now exercise rollback and corrected replay. Grail handles the transaction. Only Campfire knows when the importer can stand in for a missing author. |
| Import a direct conversation | `Import::Slack#create_room` filters private channels to active users and passes the complete list to `Rooms::Direct.find_or_create_for`. `User#deactivate` retains direct memberships. | `chat/import_rooms.go` identifies archival directs. `RoomChange.memberSource` gives lookup and creation the same participants. Campfire owns this distinction because account status affects access and historical identity differently. |
| Return to the last room | Once’s `TrackedRoomVisit` uses Action Dispatch’s permanent cookie jar. Home prefers that room and the index opens the newest one. | [Campfire](../../examples/campfire/web/controllers/rooms/rooms_controller.go) uses a plain HTTP cookie and checks membership before following it. Grail discards the staged cookie if rendering fails. Campfire chooses when a visit counts, the 20-year expiry and the fallback room. This is the only plain preference cookie across the examples. It repeats the flags in [SessionCookie](../../web/session_cookie.go), but using that setter would rotate the CSRF secret on every visit. If another app needs a preference cookie, share the flag defaults and validation without the session change. [Two tabs](../../examples/campfire/web/testdata/last-room.mjs) verify that receiving a message in the background leaves the last visit alone. |
| Start a direct conversation | `Rooms::Direct.find_or_create_for` looks up the exact set of members inside a transaction | SQLite apps that must serialize a lookup and insert share the same locking problem. Active Record’s SQLite adapter and [Grail’s opener](../../record/sqlite/open.go) select immediate transactions. Callers use [the same operation](../../record/sqlite/transaction.go) inside a transaction, where Grail creates a savepoint. `RoomChange.Save` decides what makes two audiences equal. A stale selection must ask the sender to choose again because silently dropping a person could open a different conversation. [Two members](../../examples/campfire/web/testdata/restart-ping.mjs) submit before either receives the new link. Deleting their Ping and starting again gives both a fresh room while cleanup of the old one is pending. |
| Restrict new rooms to administrators | `RoomsController#ensure_permission_to_create_rooms` checks the same rule as `users/sidebars/show`. The open and closed controllers select new and create through Rails callbacks. | Grail dispatches the filter for both actions. Campfire defines `canCreateRooms` once for the sidebar, filter and transaction. A [draft opened before a policy change](../../examples/campfire/web/testdata/room-creation-policy.mjs) shows why hiding the link alone fails. Campfire exempts direct conversations. |
| Rename or reopen a room | `Rooms::Open` uses Active Model’s `type_previously_changed?` to grant access only on creation or conversion. When a ban ends, renaming a room created during the ban leaves the user outside. | [RoomChange](../../examples/campfire/chat/shared_rooms.go) reuses the type read for authorization. Room edits and deletion use SQLite’s `DELETE … RETURNING` with Grail’s `sqlite.Collect` so neither needs a second list or a comparison in Go. Campfire chooses who gets a refresh or disconnect. Rails preserved all seven tested membership sets on rename. [504 cases](../../examples/campfire/chat/room_matrix_test.go) check access and both deliveries. Restoring unconditional grants failed six. |
| Add a room setting or change sidebar order | `app/controllers/rooms/{opens,closeds,directs}_controller.rb`, `users/sidebars_controller.rb` | `web/controllers/rooms/room_forms_controller.go` shares the form and binds allowed actions by kind. `chat/room_settings.go` checks membership. Keep direct recency in the database and locale ordering in the browser. Boosts reuse `broadcastChange` so the ordering rule has one owner. |
| Leave a room while changing who can enter | `Rooms::ClosedsController#update` revises memberships and redirects through the room. The next request sends the former member home. | Every app with a checkbox list has to handle omitted IDs. `web.FormIDs` parses them once. Campfire rejects an empty room, checks current access inside `RoomChange.write` and sends a departing editor straight home. `FlashStore.Redirect` carries the notice. A team that lets administrators manage rooms from outside would change the access rule and destination. [Two tabs and a reader](../../examples/campfire/web/testdata/room-self-removal.mjs) exercise both choices. |
| Cancel two reads while leaving a room | Action Cable’s `Connection#reopen` schedules an open for an active socket and opens immediately for a closing one. Rails Campfire’s `RefreshRoomController` retries once after a disconnect. | WebKit canceled history and sidebar together. Each failure tried to reopen the socket before `pagehide`. Now both close it and [one disconnect](../../examples/campfire/web/assets/room.js) schedules the early retry. [Delivery](../../examples/campfire/web/testdata/delivery.mjs) checks socket identity and draft recovery. Action Cable owns ordinary retries. Campfire chooses a shorter wait to keep the composer usable and knows the sidebar remains mounted even without a timeline. |
| Retry an import with two tabs open | Rails Campfire’s `Import#retry_later` broadcasts a refresh and `RetriesController#create` redirects to the import. | Campfire owns the choice to reload on a status change. [Chromium](../../examples/campfire/web/testdata/imports.mjs) held the POST response until a second tab showed progress. The first tab reloaded and canceled the redirect. [The submitting tab](../../examples/campfire/web/assets/import-progress.js) now lets the redirect handle that update. |
| Restore a live page from browser history | Rails Campfire uses `turbo_stream_from @import` and `Import.broadcasts_refreshes`. Action Cable’s `Consumer#disconnect` disables automatic reconnect. | Every client that disconnects on page hide needs a restoration policy. Grail confirms subscriptions before clients refresh. Campfire’s [shared client](../../examples/campfire/web/assets/connection.js) now reloads both rooms and imports on a persisted restore. A stopped import has no timer to recover a missed retry. In Chromium with simulated lifecycle events and Cable replies, the restored page went from zero active subscriptions to one. |
| Show who is typing | `TypingNotificationsChannel` supplies the current user. `TypingTracker` expires names after five seconds. | Grail [forwards JSON](../../actioncable/stream.go) after checking access. [Campfire](../../examples/campfire/chat/typing.go) derives the sender inside the publishing transaction. The room tracks authors by ID so one person stopping leaves a namesake visible. The timeout and when to send a stop belong to the editor. |
| Catch a logout during socket setup | `ApplicationCable::Connection` rechecks sessions every minute because a socket may miss a disconnect during registration | `web/channels/connection.go` supplies the remote identity and a session check. Action Cable runs that check before welcome and on the heartbeat schedule. Grail stops retries on an invalid session. Losing one room instead permits a reconnect to the others. Campfire owns the membership check and `actioncable.Forward` applies it before subscription and each delivery. |
| Refresh unread rooms | `Message::Broadcasts` queues one job to publish to private user streams | Rails’ `SortedListController` also reorders open directs. Campfire’s `chat/presence.go` selects unread recipients and live direct readers in the post transaction. One private refresh lets `web/assets/room.js` reload the current order and badges without tracking read times per room. Grail batches publication and rolls it back with the post. |
| Disconnect a reader during shutdown | Action Cable’s `unsubscribe_from_all` runs the unsubscribe callback. Rails Campfire’s `PresenceChannel` marks the member absent. | [Campfire](../../examples/campfire/web/channels/presence_channel.go) removes just this tab’s visit. `web.ReportErrors` also wraps the socket so a failed removal reaches the default subscriber. Each visit gets its own reporting scope. [TestServerLifecycle](../../examples/campfire/main_test.go) forced a failed deletion at SIGTERM and saw zero reports before the fix. |
| Change how long a reader stays present | `Membership::Connectable` sets a shared 60-second deadline. `PresenceChannel` marks the room read on entry and only renews on refresh. | Keep the 50-second heartbeat in `web/assets/room.js` shorter than `presenceLifetime` in `chat/presence.go`. Each tab owns a visit so a late close cannot evict another tab. Both unread and push decisions use its stored deadline. Grail stops streams and runs cleanup once. Campfire chooses how long to wait for SQLite to delete the visit and what a missed heartbeat means. |
| Rejoin a room after access changes | Once’s `RoomMessagesChannel` verifies the stream name and checks membership. The Rails consumer reloads subscriptions on welcome and forgets rejected ones. | [Forward](../../actioncable/stream.go) checks access at subscription and before each send. Campfire’s [RoomSession](../../examples/campfire/accounts/authentication.go) pins the membership because leaving and rejoining changes who may receive queued messages. Another app may grant access for a whole session. Neither app needs to implement the replay loop. |
| Jump from a permalink to the latest messages | [Rails Campfire](../../examples/campfire/testdata/grail_room_jump_test.rb) keeps the composer attached. `MessagesController#returnToLatest` refreshes the last page and applies held posts. | A full navigation lost the draft when local storage was full. The [jump and confirmed send](../../examples/campfire/web/assets/room.js) now share the same history refresh. [Chromium](../../examples/campfire/web/testdata/missed.mjs) checks the draft and editor survive. Grail handles delivery order. Campfire decides which history window to show and when to leave a permalink. |
| Add a sound command | `Sound::BUILTIN` supplies Active Support’s `index_by`. The client also lists names in `client_message.js`. | [One map](../../examples/campfire/web/helpers/sounds.go) keys each command once. Its keys supply the composer list and MP3 names. [The test](../../examples/campfire/web/sounds_test.go) compares both with the files. All 56 names, labels, images and dimensions matched Rails. Grail serves the assets. Only Campfire interprets `/play` and decides which sounds have artwork. |
| Deliver a post to a larger room | `MessagesController#create` renders once for the author and the broadcast. Action Cable’s `stream_from` forwards the shared payload. | [Campfire](../../examples/campfire/web/delivery_test.go) renders once. In five runs with 1, 32 and 128 subscribers, publication averaged about nine SQL calls for plain posts and twelve for mentions. Delivery averaged 2, 33 and 130 calls respectively. Grail shares overlapping log reads. Campfire checks each session and membership because one reader may have left. Adding one byte in `Forward` failed the comparison with the bytes returned by `Draft.Publish`. |
| Add a live room event | `app/channels/room_messages_channel.rb`, `lib/rails_ext/room_streams_are_authorized.rb` | Reuse the room stream, renderer and existing subscription. A new audience requires a channel entry in `web/channels/connection.go`, a membership check and browser subscription. Handlers follow the wire name under `web/channels`. The [reconnect test](../../examples/campfire/web/channels/room_messages_channel_test.go) failed when the channel checked only the session after membership removal. |
| Replace a caption and file together | `messages_controller_test.rb` expects one replacement broadcast after updating the body. | [TestAttachmentEditRollback](../../examples/campfire/chat/files_test.go) rejects a chunk, the caption or the search write. Each failure must preserve the original bytes, file identity, caption and index without rendering an edit. Discarding the transaction error failed all three cases. |
| Change posting, editing or history | `messages_controller.rb`, `app/models/message/{broadcasts,pagination}.rb` | `web/controllers/messages/messages_controller.go` binds the input and templates. `chat/messages.go` rechecks membership and commits the rendered event with the write. Review repeated view and action declarations together when changing a response. |
| Open a link among simultaneous posts | [Rails Campfire](../../examples/campfire/testdata/grail_room_queries_test.rb) compares timestamps alone in `Message::Pagination`. Only the anchor survives among 4,001 ties. Active Record separately requires a unique component for batch cursors in `relation/batches.rb`. | Every app paging through ties needs a stable order. Grail handles [ordinary batch comparisons](../../arel/batch_bound_test.go) and [snapshot lifetime](../../record/sqlite/transaction.go). [Chat](../../examples/campfire/chat/messages.go) chooses the first surviving visible anchor, orders by time and ID, and reads both sides in one statement. A batch iterator cannot express that recovery rule. [TestTiedPermalink](../../examples/campfire/chat/permalink_test.go) checks all 81 IDs in four calls including transaction boundaries. |
| Follow the editor from a card or detail page | `messages/_actions_menu.html.erb` uses `edit_room_message_path`. Rails’ `Mapper` resolves the action name. | [Campfire](../../examples/campfire/web/controllers/messages/messages_controller.go) supplies the room and post IDs. Grail’s `Paths.Edit` supplies the suffix, as in Stockroom. Rails generated and recognized `/rooms/1/messages/1/revise` with `path_names`. Changing Grail’s suffix in a test build exposed two hand-built links. Both editors then passed in Chromium. The browser test now opens the standalone editor through its link. |
| Show Edit to the right reader | Rails Campfire’s `MessageFormatter` marks the reader’s posts with `message--me`. Its CSS also checks the administrator class. | Keep the viewer selector in the room page. The shared card stays identical for every reader and the native menu works before JavaScript runs. With scripts disabled, [a member](../../examples/campfire/web/testdata/moderation.mjs) could edit their own post and saw no Edit link on another writer’s post. The server checks permission again on each request. |
| Respond to a Turbo submission | Rails Campfire renders `messages/create.turbo_stream.erb` or calls `render turbo_stream:` in `Accounts::CustomEmojisController`. Action Controller dispatches the registered renderer. | Grail sets the media type and stages the response. Campfire chooses the target and status. `RenderTurboView` handles emoji and composer errors. `RenderTurboStream` reuses the exact bytes committed for broadcast. A new error template needs no response writer or controller helper. |
| Disable the render cache | `ResponseCache#budget` reads `CAMPFIRE_RESPONSE_CACHE_MB`. The Rails model returned 64 MiB by default, 1 MiB for 1 and zero for 0, −2 and invalid text. | Grail’s `cache.Memory` enforces each byte limit. [Campfire](../../examples/campfire/internal/rendercache/cache.go) chooses the split so a flood of new cards cannot evict linked bodies. Both stores retained data at zero before the fix. Separate processes passed at zero and one MiB. With caching off, room query counts, access checks and Chromium search passed. |
| Change the message card | `messages/_message.html.erb`, `MessagesHelper#message_fragment_cache_key` and the collection cache | Change `messages/_message.html.grail` once for history, detail and append. The fragment digest tracks partial edits. `Post.PresentationKey` includes the loaded author and boosts. Keep viewer controls outside the shared card so workers can render it with no session. A new helper must work with `ApplicationHelper` alone. |
| Add a second client for boosts | Rails’ bot controller inherits the browser controller’s broadcasts and renders JSON on create. | [Browser](../../examples/campfire/web/controllers/messages/boosts_controller.go) and [bot](../../examples/campfire/web/controllers/bots/boosts_controller.go) actions pass the same two templates to [chat](../../examples/campfire/chat/boosts.go). [Grail](../archive/DECISIONS.md#d131-bind-broadcasts-to-a-typed-view-and-a-snapshot) pins the template revision and binds the renderer. Campfire decides whether a live update can replace a redirect. A bot needs the created record even when the browser can skip a fetch. |
| Move browser boosts under another parent | Rails builds nested helpers from `resources`. See `messages/_actions_menu.html.erb` and `messages/boosts/_boost.html.erb`. | [BoostPaths](../../examples/campfire/web/routes.go) uses Grail’s `Paths.Nested`, also used by [Stockroom](../../examples/store/web/controllers/subscribers_controller.go). Moving the collection exposed a stale redirect. Renaming the frames lost the touch input and let a late response erase a newer reaction after reconnect. Both trials pass with the menu and touch handler reading the rendered targets. Campfire chooses when live reactions supersede fetched HTML. Bot URLs stay independent. |
| Type a boost while the form loads | Rails Campfire’s `soft_keyboard_controller.js` focuses a temporary input. Delaying Turbo in live Chromium let the real field steal focus back from the composer. | Grail binds the form. Campfire decides which of two drafts should receive the next keystroke. [Boosts](../../examples/campfire/web/assets/boosts.js) waits for the keyboard to finish composing a character or lose focus before transferring the selection. Replacing the input during composition duplicated text. [The browser test](../../examples/campfire/web/testdata/boosts.mjs) types through both links, including a final edit during render and a switch to the composer. In [Playwright WebKit](../../examples/campfire/README.md#check-touch-input), the click reported a mouse and focus briefly reported a zero caret. Reading the touch on pointer release and waiting for selection restoration fixed both links. Other Turbo forms need no temporary field. |
| Copy a message link | `messages/_actions_menu.html.erb` calls `room_at_message_url` with the request origin | The menu reads the existing permalink anchor. The browser supplies the reader’s scheme, host and port. A route change touches neither the clipboard code nor the broadcast. Keep feedback and retries with Campfire’s popover because a different message may already be open when the write returns. |
| Confirm a post after losing the HTTP reply | `app/javascript/controllers/messages_controller.js`, `messages_helper.rb` | `web/assets/composer.js` matches pending posts by author and client ID. The shared `messages/_message` partial carries both on live cards and history. Keep the client ID stable on edit so reconnect needs no second lookup or receipt table. Use the database ID to address the actual message. |
| Change searchable text | `app/models/message/searchable.rb`, `searches_controller.rb` | Change extraction in the message writer and rebuild existing documents via `cmd/reindex`. `chat/search.go` owns matches and `accounts/search.go` owns personal history. Keep these lifetimes independent. Include caption clearing, replacement and deletion in the same check. |
| Change who can see a mention | `Message::Mentionee` filters Action Text attachables through current room users | `chat/mentions.go` resolves signed references for the current room in batches. [richtext.ScanMany](../../richtext/document.go) verifies each token once per page. Chat must check membership again per room and [before push delivery](../../examples/campfire/chat/notifications.go). Moving a message or revoking access changes who can see a name or receive a push. Search never indexes the name. Ordinary text requires no lookup. |
| Add a custom emoji, mention or link preview | `custom_emojis_helper.rb`, `lib/rails_ext/action_text_attachables.rb`, `app/models/opengraph` | `chat/shortcodes.go`, `chat/mentions.go` and `chat/preview.go` resolve different data. Keep public emoji, membership-bound names and remote metadata distinct. Reuse `richtext` for markup and verify output in cached, edited and live cards. |
| Import a bundled Discord attachment | `Import::Discord#file_for` wraps the whole archive entry in `StringIO`. Active Storage’s `Service#open` streams chunks to a temporary file. | [Download](../../examples/campfire/imports/download.go) streams the entry into the same `storage.SpoolUpload` as a remote file. Campfire checks cancellation between reads and skips damaged entries while stopping on local spool errors. [BenchmarkBundledAttachment](../../examples/campfire/imports/download_test.go) measured 33–35 KB allocated per 8 MiB copy, down from 17 MB with `io.ReadAll`. |
| Follow a redirect from an imported file or a pasted link | `Import::Download` resolves relative locations. `Opengraph::Fetch` requires absolute HTTP URLs. Both call the private network guard at each hop. | Grail's `publichttp.Transport` checks and dials each destination. Campfire gives previews ten seconds including the image check. Imports allow five minutes and relative redirects, suppress referrers and stream into `storage.SpoolUpload`. Keep the two redirect policies with their callers. |
| Serve a download or a seek within it | `test/controllers/ranged_downloads_test.rb` checks serving directly and handing off to Thruster | Every app serving a file must handle partial GET and HEAD, invalid ranges and interrupted reads. Grail’s `storage.ServeDownload` handles them once. Campfire supplies a reader that checks room access and file identity between chunks. Its database holds the bytes, so there is no disk path to hand off. |
| Share a file | `web_share_controller.js` probes the file with `canShare` and offers a second tap if the first expires. | `storage.ServeDownload` handles filenames and ranges for [Inventory](../../examples/sqlite/original.go) and [Campfire](../../examples/campfire/web/controllers/messages/attachments_controller.go). Only Campfire substitutes Share for Download in its installed phone layout. Its [menu and viewer](../../examples/campfire/web/assets/viewer.js) require both a share method and a positive file probe. With only the probe, the [browser test](../../examples/campfire/web/testdata/files.mjs) lost Download. Closing either surface cancels the transfer and discards the pending retry. |
| Display an upload limit | `RoomsHelper`, `Message::Attachment`, webhooks and the blob partial use Rails’ `number_to_human_size`. | [storage.HumanSize](../../storage/size.go) replaces two rounding algorithms and the choice between browser and server labels. [Campfire](../../examples/campfire/chat/attachment_limit.go) alone treats a zero limit as unlimited. A generated shop rendered a photo limit. Of 103 live Rails comparisons, 101 matched. Grail changes units at exact powers of 1024. Rails promoted the value one byte early at PB and EB. |
| Accept a new attachment format | `app/models/message/attachment.rb`, `app/jobs/message/transcode_video_job.rb` | `chat/files.go` owns original bytes and access. `chat/media.go` publishes derivatives and repairs old posts. Keep decoding and download rules in `storage`. As in `config/initializers/max_attachment_size.rb`, browser, bot and import limits come from one setting. Keep `internal/settings` separate from database startup so backup and password recovery can run without chat or valid delivery settings. |

The import worker, history and destination tests passed with Go’s race
detector. The Rails import, retry, archive and origin tests passed 43
assertions across 16 cases.

The Rails import, presence, unread and message channel suites passed
26 tests with 61 assertions. Chromium’s `TestBrowserImports` failed on
the prior build when the restored observer stayed disconnected. With
the shared client, the observer saw the other tab retry and the worker
stop the import again. Delivery, bots, room navigation and resubscription
with Rails’ JavaScript client passed. The boost composer passed in
Chromium. Isolated HTML and touch inputs preserved 16 🔥 in Chromium
and WebKit.

## Development mail previews

Rails Campfire’s `test/mailers/previews` calls the two mailers with a
real user and join code. Running all three through `ActionMailer::Preview.call`
with fixtures produced six parts and sent no mail. Rails lists previews
and serves the requested part in `Rails::MailersController`.

[Campfire](../../examples/campfire/cmd/mailers/main.go) and
[Stockroom](../../examples/store/cmd/mailers/main.go) supply sample data.
The [index](../../mailer/preview/index.go) owns part selection and the
loopback server. Both apps can omit route registration, listener setup
and a second copy of the email layout. A new Campfire example pairs a
template name with the same page builder the worker uses. Keeping those
inputs explicit lets us use inert links without a database or signing key.
As in D99 the browser sees bodies only. Stockroom separately supports
MIME export.

Chromium followed all eight links with empty process environments and
loaded Campfire’s 192 px icon inline. Pointing the plain-text link at
HTML broke the browser test. Importing the web package for that
file grew the preview command’s race build from 44 to 96 MiB. Reading
the icon from the example directory restored 44 MiB (warm build 2.0 s).
The standalone commands add 41 lines across both apps. Shared preview
code grew by 83 lines, with 78 additional test lines. No generated code
or database statements changed. Allocations and cold build times remain
unmeasured.

### Room and message controllers

Rails Campfire shares `RoomScoped` across nested resources. Grail’s
`RoomScopedController` parses the parent ID after authentication. Chat
checks membership when it reads or writes. Moving eight controllers out of
the root package removed `PageController` and its shared mail, upload and
push settings. Changing an attachment response now involves one controller
and its HTTP test. Adding a nested URL still requires checking precedence
against room forms and anchors in the application router.

The room and message suites run independently. Reversing the route groups
lost the anchor in `TestRoomPrecedence`. The corresponding 13 Rails
controller suites passed 125 tests with 785 assertions.

Stockroom previously spread one controller across four files. Products,
subscriptions and partial API updates now each have a controller. The
route table shows that GET confirms an unsubscribe and POST removes it.
Pointing GET at deletion failed `TestRestock`. The inventory package owns
the grouped query and the template builds links from each ID, removing
two precomputed URLs per row. All 126 Stockroom tests passed under the
race detector, including Chromium and six Rails comparisons.

### Generated shops

Rails generates a controller under `app/controllers` and includes the
authentication concern in the application controller. Grail previously
put product actions and route setup in the same Go package. The generated
shop now pairs `web/controllers/products_controller.go` with
`web/views/products/`. Change an action and its binding in one file.
Move the collection in `web/routes.go`. Run `go test ./web -run TestProducts`
to exercise the real routes. Unlike Campfire’s isolated feature tests,
this test still builds the router.

The [portrait extension](../../examples/guides/web/content/portrait.md) adds two actions in one
nested controller file and mounts them with `users.Portrait(application(db))`.
It inherits sign-in without importing the router. One extra file,
`web/views.go`, passes embedded views down to controllers. The five
scaffold templates grew by seven lines in total. The generator grew by
123 production lines and its tests and fixtures by 77, mostly to protect
developer edits when installing authentication. No new framework API or
database operation was needed. Generated output size, build cost and
allocations remain unmeasured.

Fresh PostgreSQL and SQLite shops passed the browser and module upgrade
tests. SQLite also passed with authentication generated first. Replaying
a failed route edit caught unwanted reformatting of the application
controller. Swapping the two import aliases caught a second substitution
in generated routes.

### Reading the route map

Rails Campfire nests resources in one file. Action Dispatch’s `resources`
evaluates the nested block before registering member actions. Grail needs
explicit precedence for crossing patterns. Previously 100 lines of setup
separated registration from dispatch. [The map](../../examples/campfire/web/routes.go)
now shows direct handlers, the bot API and browser precedence together.
[Startup](../../examples/campfire/web/application.go) costs one extra file
and 24 net lines across both files, including imports.

Previously `rooms.Register` returned a parent for `messages.Register`.
Now the map reads `room.Resources(...)` then `message.Resource("attachment", ...)`.
Tracing the attachment to its action and inherited filters takes three
other files instead of five (attachment, room scope and application).
Avatars and bot writes still take three each, including their feature’s
route file. Neither crosses a feature boundary. Counts exclude path
constants and domain calls.

Rails’ routes inspector enumerates registrations. A test-only Go trace
recorded the matched pattern, action, filters and form protection for
68 dispatches in Campfire and Stockroom. All 15 distinct traces matched
before and after. The trace misses unvisited routes, obscures anonymous
filters and cannot explain which overlapping pattern wins. Keep precedence
visible in Go. The change removed nine net lines. The three affected Go
archives grew 0.34% combined on Go 1.27.5 arm64. Request handlers and
queries stayed the same. Timing and allocations were unmeasured.

All 27 captures agreed with Rails. The 45 focused race tests included
six Chromium cases. Mounting attachments directly on rooms broke
`TestAttachmentAccess` (404 instead of 302). Prioritizing room forms
lost the anchor in `TestRoomPrecedence`. Bypassing the avatar session
filter returned 200 where `TestProfilePortrait` expects a redirect.

### Process health

Rails routes `GET /up` to `Rails::HealthController` with optional JSON.
Campfire and generated shops both built an outer mux with two probes
and a fallback. [WithHealth](../../web/server.go) replaces five lines
with one in each app. The caller still decides whether probes pass
through proxy validation. Stockroom keeps its own routing.

The wrapper adds ten framework lines and 27 test lines. Go 1.27.5 arm64
archives for web and Campfire web grew 1,748 bytes combined. Build time
was unmeasured. Before and after, HTML used 11 allocations (1,088 bytes),
JSON 18 (1,472) and a fallback 404 used 16 (1,136), including the recorder.
Probes work with a nil database. Rails passed four tests with 22 assertions.
Both generated shops passed in Chromium. Accepting POST broke the web
test. Dropping the JSON route returned 400 in Campfire’s proxy test.

## Independent feature change

A fresh reviewer at `54f561fd` used only public guides and Campfire code
to add a printable profile, then compared the change with Rails. The
trial stayed outside the shipped app. A standalone page inherited sign-in
and read the viewer’s profile without loading rooms or transfer links.
The first version touched seven files. An overlapping build saw an
undefined path constant before edits finished. The complete build passed.

The reviewer found two avoidable lookups. The [guide](../../web/README.md#finding-a-controller-and-its-views)
now distinguishes isolated filter tests from full-router tests. A second
version replaced a shared path constant and forwarding helper with
`profilePage.SummaryPath()`. It touched six files, all in the web layer.
Both versions passed the profile checks. The second passed Grail lint.
The HTTP test checked anonymous return paths, link discovery, escaping,
cache policy and isolation between two signed-in users.

Rails’ `Mapper` and `RouteSet` generate links. Grail’s [offline trial](#generating-links-without-registering-handlers)
left broken links after a move. The local method shares the parent path and
child segment with registration. The HTTP test catches a change in nesting.
Rails’ `ImplicitRender` finds the view after the action. In Go,
`Page(...).WithoutLayout()` selects the printable document, `LoadViews`
checks it at startup and `Show: show.Run` exposes the read through filters.
Combining those steps for a single read would leave a second convention
for the sibling profile’s frame and update. The [typed binding trial](builds.md#typed-action-selection-after-the-controller-split)
saved two lines there and required regeneration. Keep one binding model.

### A private profile setting

A reader traced a checkbox from the profile to the viewer. ONCE permits
names and Rails takes the types from the model. Campfire's upload helper
assumed text. A `*bool` in a test overlay failed at startup. Using typed
fields in [profiles](../../examples/campfire/web/controllers/users/profiles_controller.go),
registration and bots costs 15 lines across four files. The shared helper
adds the avatar at startup. There is no new API, generated code, build
step, request-time allocation or query. Omitted, off and on worked.
Blank, lone, reversed and duplicated values failed.

Inferring types from database tags also parsed those edits. In a fresh
shop it lost the key for `Products.InventoryCount` when rendering. Keep
the typed field for both jobs. Permitting an email on verified signup or
accepting a blank checkbox broke `TestVerifiedSignup` or
`TestNullableCheckbox` respectively.

The reader also found relative fixture paths. From an empty directory
`TestViewerProfile`, `TestRoomReplayAfterRevocation` and `TestRepairCounts`
failed before setup. All passed with the migrations embedded at boot.
Both generated shops ran the [same pattern](../../testdb/README.md).

### Sign in for a request test

ONCE’s `SessionTestHelper#sign_in` submits the form. Action Dispatch
keeps the response cookies. Campfire still exercises that path in login
tests. A feature test often already has a token from `accounts.SetUp`.
At 34 test sites we replaced hand-built or copied cookies with
`client.SetSession(controllers.SessionCookie, token)` or the shared
`signedIn` helper. The application chooses the user. Its actual cookie
policy handles the origin, removal and reset of the form secret.

The 24 Campfire test files gained two lines in total, including imports
and concurrent lint edits. The scaffold templates gained one. The 19
extra lines in `webtest` add no production work, build step or query.
Replaying the headers cost 46 allocations (3,056 bytes) per test sign-in
on arm64, up from 5 (144 bytes) to plant a literal cookie. Importing
`web` grew the helper’s dependency count from 202 to 257. The isolated
profile test build already included it and stayed at 409 packages.
`TestSessionTransition` failed when the helper ignored HTTPS and when
it kept only the first response cookie.

The same profile test exposed a missing upgrade view when it sent a
Firefox 114 request. The application and isolated controllers now share
`NewApplicationController`. The test checks the upgrade page directly.

Five features share [the browser test routes](../../examples/campfire/web/internal/controllertest/controller.go).
Each calls its own registration function. A trial without form protection
failed both password reset and invitation rotation. Public image routes
belong to Campfire, so the split stays in its test package.

Rails resolves `app/views` from the application root. Moving an isolated
Campfire test up one level to `web/controllers` broke `os.DirFS("../..")`
with `open assets: no such file or directory`. [webtest.Files](../../web/webtest/README.md#test-one-controller)
finds `web` beside the nearest `go.mod`. Both package depths passed,
as did Stockroom’s controller and editor tests. Six test files lost one
line overall. The helper adds 32 lines, no dependencies, generated code
or database calls. Looking up the directory cost 4.6–5.2 µs and 21
allocations per setup on arm64. A fixed path took no allocations.

## Verification across revisions

At `8c926efc` the [inventory](../../examples/campfire/testdata/inventory.rb)
loaded 994 cases from 146 test files in Rails Campfire `8a58768a38d3`.
It checked the [case maps](../../examples/campfire/testdata) against the
external run and confirmed that all 310 mapped Go tests passed. When
we replayed the same results without the `TestBrowserComposer` pass,
the inventory named the missing test. Rails Campfire defines the behavior.
The [cutover](../archive/COVERAGE-HISTORY.md#campfire-case-inventory)
preserved the PostgreSQL prototype’s useful regressions.

The full run passed 1,198 required tests, formatting and both linters.
Across 5,229 functions, the highest CRAP score was 15 with no exemptions.
Eight `main` functions had zero coverage. The external run passed 1,253 required
tests and exercised 72 Playwright checks, 158 Rails comparisons and all
three Solid repositories. All 60 fuzz targets passed. The independent
review above exposed two guide gaps. Both documented profile test
commands passed in place.

The [device checks](../roadmap.md#campfire-replacement) remain open.
Simulated browser input cannot establish phone keyboard or native sharing
behavior, real microphone capture or Safari playback. Live push delivery,
offsite backup durability and provider reconciliation also require separate
operational evidence.

### Firefox media recheck

Use the installed browser directory for `PLAYWRIGHT_BROWSERS_PATH` and
set `GRAIL_PLAYWRIGHT` to the matching module. The [Campfire checks](../../examples/campfire/README.md#check-media-playback)
also cover the worker's video output and voice recording.

```sh
for engine in webkit firefox; do
  ONCE_MEDIA_BROWSER=$engine go test -race -count=1 ./examples/campfire/web \
    -run '^TestBrowser(MessageMedia|VoiceNotes)$|^TestBrowserMessageFiles$/^(upload_and_manage|touch_sharing)$|^TestBrowserComposer$/^boosts_and_emoji$' || exit 1
done
```

On macOS, Firefox 159 (Playwright 1.65.1, build 1572) stalled on an MP3
when Playwright launched it through a symlink to `firefox-1572`. On a
page with just an audio control, two fresh launches through the link
loaded metadata but stayed at time zero. Two launches from the install
directory played the clip to the end. Both paths resolved to the same
executable. Campfire reproduced the same difference. With the direct
path, Firefox and WebKit (build 2388) passed all five scenarios with
the original assertions and timeouts. The tests use synthetic audio.
