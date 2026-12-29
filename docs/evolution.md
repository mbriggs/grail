# Evolving a generated shop

Start with the [shop walkthrough](../examples/guides/web/content/shop.md).
Keep the same application as you add features. Compare the resulting code
with [Stockroom](../examples/store) for inventory and [Campfire](../examples/campfire)
for nested resources, permissions and live updates.

## Review a change

1. Make the smallest useful edit in the generated app. Keep the diff so a reviewer can see which decisions the developer owns.
2. Try the same change in the closest example. Keep each app’s access rules, transaction boundaries, error behavior and response formats.
3. If the edit spreads, try changing the generated code first. Extract shared behavior when callers repeat a decision or risk losing a guarantee.
4. Exercise a rejected request and an earlier customization. Run another generator if it touches the same files. Add the smallest lasting check to the existing suite.
5. Record the before and after with the change. Name the files touched, concepts introduced, queries added and existing behavior the application now has to implement. Explain any tradeoff.

## Scenarios under test

[The generated shop](../cmd/grail/new_test.go) edits real application files, then
runs the app’s tests after more generation. Keep the edits cumulative. Add a
named helper there when another feature needs the same test environment.

| Edit | What should stay local | Evidence |
| --- | --- | --- |
| Add scalar columns | Keep routing, controllers and request tests unchanged | [TestScaffoldColumnEdits](../cmd/grail/controller_size_test.go) compares generator output for both engines |
| Put the count first on New | Change one template. Keep submitted values and field errors | [customizeProductFields](../cmd/grail/new_test.go) and [the form guide](../examples/guides/web/content/forms.md#layout) |
| Show a low-stock warning and render a product card | Change Show and its template. Keep the lookup for Edit and rejected updates | [enrichProductShow and addStockCard](../cmd/grail/new_test.go) |
| Add member and nested routes, then generate more resources and authentication | Preserve the application’s routing and controller edits | [TestNewApp](../cmd/grail/new_test.go) |
| Enrich the editor | Rebuild page data on 422 and 409. Check access before redisplay and keep the submitted version | [TestEditorChoices and TestFormPageAccess](../web/form_pages_test.go), [Stockroom requests](../examples/store/store_test.go) |
| Give forms the application's own look and controls | Declare one renderer or builder in Go. Keep field names, submitted values and errors as they are | [TestControlRenderer and TestPlainForm](../web/form_renderer_test.go), [Campfire's PanelForm](../examples/campfire/web/helpers/forms.go) |
| Add help under a field, or a control Grail doesn't have | `hint:` on `f.Row` links itself to the control. `f.Field` gives a component the name, value and error, and the form still decides which fields exist. A renderer arranges a row from `c.Parts` instead of splitting its HTML. No query is added | [TestRowHint, TestCustomControl and TestRowParts](../web/form_renderer_test.go), [the form section](../helper/README.md#style-your-forms) |
| Answer one error the same way in every action | Declare a `Rescue` filter once. Actions return the error. It runs after transactions roll back and drops the failed action's headers and cookies. Nothing is rescued once the action succeeds | [TestRescue](../web/rescue_test.go), the generated password resets and [Campfire's](../examples/campfire/web/controllers/authentication/password_resets_controller.go) |
| Add a photo to a form | Add one `Form.File` call after `RecordForm`. The row, message and multipart encoding follow from it. A plain `FormTag` upload keeps `SingleFile`. A `FormWith` template must now declare its file fields. No query is added. Campfire's and Stockroom's uploads stand alone, so neither uses it | [TestFormFile](../web/form_file_test.go), [the files section](../web/README.md#files-and-secrets) |
| Limit attempts on an action | Declare `web.Limit` as a filter. It replaces the check at the top of the action and fails closed. Limits that depend on a checked form field stay in the action | [TestLimitFilters](../web/limit_filter_test.go), the generated sign-in and [Campfire's](../examples/campfire/web/controllers/authentication/sessions_controller.go) |
| Limit work, not attempts | `RateLimit.Check` before the work and `Record` after it, so a failed request uses nothing up. Check adds one read of the counter. Requests that arrive together can go a little over, so guessing still needs `Allow` | [TestCheckAndRecord](../web/throttle_test.go), [the guide](../web/README.md#limit-requests) |
| Word every refusal in one place | Limits and busy uploads return a `ThrottleError` with a Scope. One Rescue or `JSONErrors` answers them, and Grail adds `Retry-After`. A Rescue that takes every 4xx must look for it first | [TestThrottleErrorAnswers](../web/throttle_test.go), [the guide](../web/README.md#say-when-to-try-again) |
| Give a resource another action | Add it to `Member` or `Collection` in the controller, keyed by its method and path. The route file doesn't change. `Custom` remains for a route outside the resource | [TestMemberActions](../web/routed_actions_test.go), [TestNewApp](../cmd/grail/evolution_test.go) |
| Edit many rows in one table | Give `ChildRecordForm` a struct of the page's own as both types. It needs no `db` tags or `Validate`. `EditOnly` stops a forged row from adding a record. `FieldsFor(row)` writes the row's hidden ID. No query is added | [Stockroom's stock count](../examples/store/web/controllers/stock_count_controller.go) and [TestStockCount](../examples/store/stock_count_test.go), [TestTableOfOwnRows and TestStaleTable](../web/table_form_test.go) |
| Accept files over a slow connection | Set `FormProtection.UploadTime`. Other requests keep the 30-second limit, and so does an upload without a valid token | [TestUploadTime](../web/upload_time_test.go) |
| Test a write that waits for another | Name both changes in `pgtest.Race`. The test fails if they never meet | [TestRace](../testdb/pg/race_test.go), [the PostgreSQL section](../testdb/README.md#test-two-changes-at-once) |
| Use an existing table whose times have no zone | Nothing changes in the code. Grail fills `created_at` and `updated_at` with UTC, whatever zone the session uses. After an upgrade, run `db:generate` once | [TestAutomaticTimeZone](../record/pg/instant_test.go), [the Times section](../record/pg/README.md#times) |
| Split a long `queries.sql` | Files such as `stock.queries.sql` join it. The generated Go file and its names stay the same | [TestQueryTopics](../cmd/grail/typed_queries_test.go), [the SQL section](../recordgen/README.md#generate-typed-sql-queries) |
| Number the pages of a list | Count first. `record.PageOf` gives the page, the page count and the offset, and keeps a number that is too high on the last page | [TestPageOf](../record/numbered_page_test.go), [TestNumberedPages](../examples/sqlite/numbered_page_test.go) |
| Add a second form with fewer fields | Give it its own input struct. If it reuses one, the summary names each field that the page left out | [TestValidationSummary](../web/form_test.go) |
| Take JSON from a script | `web.ReadJSON` fills a struct within a size limit, and one `Rescue: web.JSONErrors` answers bad requests in JSON. `generate controller NAME --json ACTION` writes both. `JSONOrForm` remains for a write that a form can send too | [TestReadJSON](../web/read_json_test.go), [the JSON section](../web/README.md#read-nested-json) |
| Take an upload outside a form | `web.ReceiveUpload` bounds its size, time and number at once, and `web.OpenFile` opens the file. The action authorizes first, since form protection doesn't run | [TestReceiveUpload](../web/receive_test.go), [Campfire's bots](../examples/campfire/web/controllers/bots/messages_controller.go) |
| Let another site call an API | List its origin and the paths in `web.App.CORS`. Browser routes stay closed, and cookies are never allowed | [TestCORS](../web/cors_test.go), [the guide](../web/README.md#let-other-sites-call-an-api) |
| Serve the same JSON to everyone | `web.PublicCache.Bytes` sets the cache policy and ETag, answers a 304, and sends text with gzip. It costs no query, and the app keeps the bytes it builds | [TestPublicCacheCompresses](../web/content_test.go), [the guide](../web/README.md#modification-dates-and-public-responses) |
| Let an AI agent work the application | `generate mcp` writes a server at `/mcp`, one example record and a test. Declare a record with `Resource` and a change with `Write`. A change says what happens if it's sent twice, and a destructive one shows a preview first. Each request costs OAuth's queries, and a write adds a read of the record on each side. The application still decides whose records a user can see | [TestMCPGeneration](../cmd/grail/mcp_test.go), [the engine's tests](../mcp/write_test.go), [the MCP guide](../mcp/README.md) |
| Let another app read or change a user's data | `generate oauth` writes the approval page, the API base and their tests. Every route under `/api/` needs a token before your code runs. To add one, register a controller and name its scopes with `oauth.Require`. Each API request costs two more queries, one for the token and one for the user, and at most one write a minute. A password reset disconnects every app, but another way of taking access from a user has to call `DisconnectUser` itself | [TestOAuthGeneration and TestOAuthPostgres](../cmd/grail/oauth_test.go), [the engine's races](../oauth/oauth_test.go), [the OAuth guide](../oauth/README.md) |
| Let users disconnect an app | `generate oauth` writes `/connected-apps` and links it from the account page. An application that generated OAuth earlier runs it again and keeps its own edits. `Disconnect` ends the app's access on every device and returns the app, so the notice can name it. The list is one query | [TestConnectedApps](../cmd/grail/scaffold/connected_apps_test.tmpl), [TestOAuthUpgrade](../cmd/grail/oauth_test.go) |
| Let in apps that describe themselves, such as Claude | Set `ClientDocuments: true`. The approval page names the site that published the app's details. The first visit fetches them from there, outside any transaction, and saves nothing until the user agrees. An app generated earlier runs `generate oauth` again for the migration and a list of edits to its pages | [TestClientDocument](../oauth/document_test.go), [the OAuth guide](../oauth/README.md#let-in-apps-that-describe-themselves) |
| Let a program in without a user | Declare a second resource with `Machines: true`, wrap its routes in `server.Protect`, and add the program as a `Machine` client with a secret. Its tokens don't work at `/api`, and users' don't work there, so a handler never has to ask which kind it got. Data that both need gets a route in each. A request costs one query | [TestMachines](../oauth/secret_test.go), [the OAuth guide](../oauth/README.md#let-programs-in-without-a-user) |
| End another person's app access | `server.DisconnectIn` works in your transaction, beside the check that the actor still may do it. The event names them. Lock both rows in the order of their IDs | [TestDisconnectIn](../oauth/secret_test.go) |
| Test a button when several forms go to one address | `Press` finds the button by its label and sends its form by `Submit`'s rules. Two buttons with one label fail the test | [TestPress](../web/webtest/submit_test.go), [the guide](../web/webtest/README.md#submit-a-pages-form) |
| Test a page that holds a challenge | `SubmitFrom` answers the page a test already has, with `Submit`'s rules | [TestSubmitFrom](../web/webtest/submit_test.go) |
| Share a filter with a child controller that lacks one of its actions | Nothing changes in the child. A misspelled name still stops the application | [TestInheritedSelector](../web/filter_binding_test.go) |
| Add pages for a table that already exists, or pages without a table | `generate controller` writes what the scaffold writes, without a migration. You name the columns the form can change, since a name like `user_type` can control access. If a new row needs one you left out, it writes no Create. Applications with their own routes get the lines to add | [TestControllerForExistingTable and TestControllerRefusals](../cmd/grail/controller_test.go) |
| Show a table without a form, or give it a second controller | `--only index,show` writes those pages and no input package. The columns you name are the ones shown. The second controller's test reuses the first one's example record, and its form gets its own input package | [TestControllerForExistingTable](../cmd/grail/controller_test.go) |
| Let a record refer to another, or to none | The list starts with a blank choice, and saving skips the check for it. Showing the record loads the other at one query, as for a required reference | [TestControllerForExistingTable](../cmd/grail/controller_test.go) |
| Mark the current tab or option in a view | Write `tab.Stock == data.Stock` in the template. Both sides must have one type. The page's data needs no extra field | [TestCompareValues](../internal/view/condition_test.go), [the query guide](../examples/guides/web/content/queries.md#search-box) |
| Use a nullable field in a view | Pass it to a helper as it is, or use `TextOr` for other words. A nil record or number fails the page and says which argument it was | [TestPointerArgument](../internal/view/call_test.go), [the helper guide](../helper/README.md) |
| Call a plain Go function from a view | List it in `Funcs` on `ApplicationHelper`. Its arguments are checked when the templates load | [TestListedFunctions](../internal/view/call_test.go), [the helper guide](../helper/README.md#change-a-helper) |
| Change part of a page after a click | Declare a `web.TurboStreamView` and answer with it when `WantsTurboStream` is true. The redirect stays for everyone else. No layout, no cache, no extra query. Campfire dropped its own `TurboError` for this | [TestTurboStreamView](../web/turbo_view_test.go), [Campfire's emoji form](../examples/campfire/web/controllers/account/custom_emojis_controller.go) |
| Send values with a button | Add `params:` and `form:` to `ButtonTo`. A visitor can change them, so the action still checks them | [TestButtonParams](../helper/button_test.go) |
| Keep the filters of a list | `HiddenFields` repeats them in the search form and `PathWith` changes one for a link. Both take the address of the list, since the request may be a form's | [TestFilterAddress](../helper/query_test.go) |
| Run a query with an empty list | Nothing changes in the code. A nil slice binds as an empty array, and a nullable list is a pointer. Before, a nil slice reached PostgreSQL as NULL and `<> ALL` matched nothing | [TestNilList](../record/pg/nil_list_test.go), [the types section](../recordgen/README.md#parameter-and-result-types) |
| Undo a migration whose table still has queries | `db:rollback` succeeds and leaves the generated Go files alone. `db:migrate:redo` does both steps at once | [TestSQLiteCLI](../cmd/grail/sqlite_test.go) |
| Run a handler around every browser route | Set `App.Wrap`, so that `grail routes` still lists them | [TestWrap](../web/registered_test.go) |
| Share a component between pages or applications | Declare its slots as fields and keep its templates beside its Go code. Pages keep their routes, data and forms. A mistake in a slot name stops the template from loading. No query is added | [TestSlots](../internal/view/slot_test.go), [Stockroom's toolbar](../examples/store/ui/ui.go), [component guide](../helper/README.md#write-a-component) |
| Add a checkbox that is not a column | Add one `Form.Checkbox` call after `RecordForm`. Keep the generated page, version check and save. Queue a job with the write and keep the choice on 422 and 409 | [evolveStock](../cmd/grail/evolution_test.go), [stock requests](../cmd/grail/testdata/inventory_requests.go) and [the form guide](../examples/guides/web/content/forms.md#command) |
| Install Turbo, Stimulus and the Action Cable client, or upgrade an older install | Keep page navigation, forms, routes and later generators unchanged. If the layout or routes were edited, change neither and print the missing lines. Keep an edited `application.js` | [TestJavascriptGeneration, TestJavascriptUpgrade and TestJavascriptCustomizedApp](../cmd/grail/javascript_test.go), [TestNewApp](../cmd/grail/new_test.go), [the frame guide](../examples/guides/web/content/templates.md#frames) and [the channel guide](../examples/guides/web/content/stock-channel.md#listen) |
| Keep reviews within their product | Generate with `--under product`. Load the product first and scope every query to it. Another product's URL cannot read, change or delete a review, and sign-in still comes first | [TestNewApp and checkNestedAccess](../cmd/grail/nested_test.go) |
| Put a product's questions on its own page | The products controller owns the page and gains one action, `Ask`. A mistake returns the same page with the submitted words, heading and links. The nested controller only changes where Destroy leads. This adds a second way to create a question, so a rule about who may ask belongs in both. Live updates leave a half-typed question alone | [checkQuestions](../examples/guides/web/testdata/tutorial.mjs), [TestFormSave](../web/form_builder_test.go), [TestWithIDs](../web/resource_filter_test.go) |
| Pick a parent by name | `category:references` lists names on the form and prints one on Show. Changing the list means editing `editor`. Each form costs one query per parent, and Show one more. A parent that stores credentials keeps its number box | [TestScaffoldParents and TestTableColumns](../cmd/grail/scaffold_test.go), [evolveStock](../cmd/grail/evolution_test.go) |
| Say that a save worked | Generated controllers call `RedirectWithNotice` and the layout prints `view.Notice`. A rejected write sends nothing, and a page for another path leaves the message alone. No key or extra query. The visitor can edit the text. `RedirectWithAlert` and `view.Alert` do the same for a failure, and an older layout needs that line added | [TestNotice](../web/notice_test.go) and each generated request test |
| Start a controller in a package of its own, with a shared base | `generate controller audience/letters new create --base Outreach --collection preview:post` writes empty actions, and a write answers 501 until you replace it. `--root` writes a page at the package's own address instead. It adds one line at `// grail:controllers`, or prints it where you removed the marker or the base needs a service. No database query | [TestPackageController](../cmd/grail/package_controller_test.go), [the web guide](../web/README.md#keep-several-controllers-in-one-package) |
| Put the pages of an existing table in a package | `generate controller shop/orders --from orders name` writes the controller, pages and test that `--from` writes elsewhere, starting from the package's base and with its sign-in. It refuses names that the package already uses. No new concept or query | [TestControllerForExistingTable](../cmd/grail/controller_test.go), [TestPackageController](../cmd/grail/package_controller_test.go), [the web guide](../web/README.md#keep-several-controllers-in-one-package) |
| Validate a form that isn't a record | `model.Field[Input, V]("name")` as before. `grail lint` now refuses a name or type that the input doesn't have, and `errs.RequireValue` replaces an `if` around a choice that nobody made. Helpers for several inputs stay unchecked | [TestLintFieldNames](../cmd/grail/lint_test.go), [TestRequireValue](../model/rules_test.go) |
| Let an agent change whatever a filter finds | The preview returns the rows it found as `Targets`, with a `Run` that changes just those. A write that searches again in its own `Run` still works, but can change rows that nobody confirmed | [TestPreviewTargets](../mcp/targets_test.go), [the MCP guide](../mcp/README.md#ask-before-something-is-lost) |
| Build an admin page for jobs | `admin.RecurringTasks` says when a task last succeeded and whether it is running, `Scheduler.RunNow` starts one by hand, and `job.Find` leads from a job's ID to its failure. Needs the `task_success` migration before new workers start. A finished job of a recurring task writes one more row in the same statement, and other jobs cost the same | [TestTaskSuccess, TestRunNow and TestFind](../job/task_success_test.go), [the admin guide](../job/admin/README.md#recurring-tasks) |
| Show every queue and its jobs to staff | `admin.Stats` counts all queues at one time, and `job.List` pages through the jobs of a queue or state, without payloads. Counting reads every job in the database. No migration | [TestStates and TestListPages](../job/list_test.go), [the admin guide](../job/admin/README.md#every-queue-and-its-jobs) |
| Send an email or call a service at most once | Wrap the one call in `job.Once` with a key for the effect. Generated password mail does. One row per effect, kept for good, and two or three small writes per call. An unclear outcome fails the job and waits for a person, so a message can stay unsent. `grail jobs:effects` lists the unclear calls, and two more commands settle one. Needs the `effects` migration before new workers start | [TestOnce and TestUnknownOutcomeParks](../job/once_test.go), [TestSettledJobRetries](../job/effects_test.go), [Campfire's mail](../examples/campfire/accounts/account_mailer.go), [Stockroom's provider](../examples/store/inventory/provider.go) and [the job guide](../job/README.md#call-at-most-once) |
| Tell a load balancer when to stop sending requests | Set `App.Ready`, and `App.Release` if a deploy has to read the version. `/ready` runs before the host check. At most one check a second, whoever asks. Generated shops ask the database with `record.Ping` | [TestReady, TestReadySharesChecks](../web/ready_test.go), [Stockroom](../examples/store/main.go), [the web guide](../web/README.md) |
| Add an action to the pages of an existing table | `generate controller Orders --from orders name --member approve:post` writes the route and an action that has loaded the row. It answers 501 until you finish it, and has no test yet | [TestControllerForExistingTable](../cmd/grail/controller_test.go), [the guide](../cmd/grail/README.md#pages-for-an-existing-table) |
| Say what was lost when a job gives up | Set `Runner.OnStop`, which gets the job's data and runs in the transaction that ends the job. It also hears of jobs that no rule is asked about: too late, or cut off by a crash in the last attempt. It does not hear of jobs that a concurrency key drops or that someone clears. `stop.Settle` takes the job off the failures, with one more statement. An earlier `OnStop` gains a parameter, `value *T`, before `stop` | [TestStopHasValue, TestStopAfterCrash](../job/stop_test.go), [TestSettle](../job/settle_test.go), [the job guide](../job/README.md#terminal-callbacks) |
| Come back when a busy service says so | Return `job.WaitUntil(t, err)`. The job goes back to its queue without using up an attempt, a rule or its place under a concurrency limit. No extra query and no migration. Nothing limits how often it may wait, so give up by age, or with `StartWithin` if the job has no steps | [Campfire's busy bots](../examples/campfire/chat/webhook_http.go), [TestBusyWebhook](../examples/campfire/chat/webhooks_test.go), [the engine's tests](../job/wait_test.go) and [the job guide](../job/README.md#jobs-that-wait) |
| Stay below what a service allows | Declare a `job.Rate` and call `Take` before the work. Without room the job waits, as with `WaitUntil`. One extra write for each call, to a row that all workers share. Not usable in `HandleTx`. Needs the `rates` migration | [Stockroom's restock mail](../examples/store/inventory/mailer.go), [TestRestockMailRate](../examples/store/inventory/mail_test.go), [the engine's tests](../job/rate_test.go) and [the job guide](../job/README.md#rate-limits) |
| Let one job answer many changes | Set `Concurrency.OnConflict` to `job.DiscardIfWaiting` and enqueue in the transaction that makes the change. A job that waits to start then stands for the new one, and it can't start before the commit. The handler must read the state itself. Needs the `conflicts` migration before new schedulers start or anything queues this way. `DiscardOnConflict: true` is now `OnConflict: job.Discard`, and a job that has started once is no longer dropped because of its key | [The shop's label sheet](../examples/sqlite/stock.go), [TestReprintSheet](../examples/sqlite/sheet_job_test.go), [the engine's tests](../job/conflict_test.go) and [the job guide](../job/README.md#when-the-key-is-taken) |
| Drop a job that is worthless when late | Add `StartWithin` to its `job.Options`. A late job is discarded with `job.ErrExpired` without running, and fails in a batch. No extra query, except one to read the clock for a bulk enqueue without `At` on PostgreSQL. A manual retry clears the limit. Needs the `start_within` migration before new workers start | [Campfire's pushes](../examples/campfire/chat/notifications.go), [TestLatePushIsDropped](../examples/campfire/chat/notifications_test.go), [the engine's tests](../job/expiry_test.go) and [the job guide](../job/README.md#jobs-that-expire) |
| Add a job, with or without a schedule | `generate job catalog/nightly Prune --every "0 4 * * *"` writes the queue, an empty `Run`, the schedule and two tests, and registers them at `// grail:jobs`. New workers return a `job.Runtime`, which also polls for schedules and delayed jobs. An older worker is updated only if nobody edited it | [TestGenerateJob](../cmd/grail/job_test.go), [the command's guide](../cmd/grail/README.md#run-jobs-before-authentication) |
| Keep the runs of a scheduled job from overlapping | Call `Recurring` on the queue. A run that is due while the last one waits or runs is skipped. `generate job --every` writes it. Apps that call `job.Recurring` don't change. No migration and no extra query | [TestQueueRecurring](../job/recurring_queue_test.go), [the job guide](../job/README.md#recurring-tasks) |
| Query by a UUID that is a string | Declare it in the query file, `-- params: id string`. Results can be strings too. Without a declaration it is a `pgtype.UUID` as before. PostgreSQL refuses a bad one, as in a cast | [TestPostgresTypedQueries](../recordgen/typed_queries_postgres_test.go), [the query guide](../recordgen/README.md#parameter-and-result-types) |
| Show in a tracker where a job panicked | Read `Stack` and `Message()` of the `report.Event`. The error's text and the logs still have the stack. The cause is now a wrapped `*report.Panic`, so a log that prints the error's type shows another one | [TestPanicStack](../report/report_test.go), [the report guide](../report/README.md) |
| Limit a length, a range or a choice | Add one call per rule to `Validate`, with its own message. A field that already has a problem gets no second message. Blank text isn't an allowed value, so put an optional field's rules in an `if`. No struct tags and no query | [TestRules](../model/rules_test.go), [the form guide](../examples/guides/web/content/forms.md#owner) |
| Read or save a nullable text | `model.Value` reads nil as blank and `model.Optional` saves blank as NULL. Both lose the difference between the two, so leave them out where it matters | [TestEmptyValues](../model/rules_test.go), [Campfire's accounts](../examples/campfire/accounts/profile.go) |
| Name a column like a query method | `key` becomes `KeyColumn` in queries and stays `Key` on the row. `db:generate` prints the new name once and the generated file keeps a comment | [TestRenames](../recordgen/reserved_test.go), [TestRenamedColumn](../cmd/grail/records_test.go) |
| Search and page a list | Edit Index and its template. `ContainsFold` treats `%` and `_` as ordinary characters. No paging API | [TestContainsFold](../record/pg/search_test.go) on both engines, [the query guide](../examples/guides/web/content/queries.md#search-box) |
| Put counts on the tabs or filters of a list | Name the conditions once. `record.Counts` counts them all in one query, and the list uses the chosen one in `Where`. If the program also needs the rows, `record.Matches` reads which ones meet each condition. A misspelled name is an error. This adds one query, so a write between it and the list can make them differ | [TestConditionCounts and TestMatches](../record/pg/conditions_test.go) on both engines, [the query guide](../examples/guides/web/content/queries.md#search-box), [Stockroom's conditions](../examples/store/conditions_test.go) |
| Run a worker before setting up password resets | Leave `RESET_KEY` unset and the other queues run. `queues` receives the mail delivery for other mailers | [checkShopBoot](../cmd/grail/boot_test.go) |
| Render another controller's page, or a fragment | Load the `web.View` and it finds the layout that `web.Page` would. Add `WithoutLayout` for a fragment, including any that an older application loads bare. Helper views stay as they are | [TestViewFindsLayout](../web/views_test.go), [Campfire's profile page and its avatar frame](../examples/campfire/web/controllers/users/profiles_controller.go) |
| Send a new row to open pages | Declare a stream and add one broadcast to the write and one tag to the page. A rollback sends nothing. Stop delivery after sign-out or lost access | [TestLiveGeneration and TestLiveWorker](../cmd/grail/live_test.go), [turbo tests](../turbo/turbo_test.go) and [the browser test](../turbo/browser_test.go) |
| Show a job's progress to several readers | Send `Reload` in the job's transaction and name the frame. Each page loads its own form or final redirect, at one request per page. Follow a lost permission to its refusal | [TestBrowserReload](../turbo/browser_test.go), [Campfire imports](../examples/campfire/web/imports_test.go) |
| Test a retry, a lost worker, what is queued, a channel or a page | Use public helpers, such as `jobtest.Waiting` for the jobs on a queue. An application's tests need no Grail internals or queue table names | [jobtest](../job/jobtest/README.md), [cabletest](../actioncable/cabletest/README.md), [browsertest](../web/browsertest/README.md) and their callers in Campfire and Stockroom |
| Bind a room, message or boost target | Use the same ID adapters for filters and actions. Keep membership checks and response negotiation in the application | [Campfire message frames](../examples/campfire/web/messages_test.go), [boost frames](../examples/campfire/web/boosts_test.go) and [room queries](../examples/campfire/web/history_test.go) |

Run `bin/verify fast` while editing. For the generated shop run
`go test -count=1 ./cmd/grail -run '^(TestNewApp|TestScaffoldColumnEdits|TestControllerSize)$' -v`.
With no dedicated `GRAIL_TEST_URL` the PostgreSQL branch skips. The
[verification tiers](../CORRECTNESS.md#running-the-checks) provision a server.
Run `bin/verify browsers` for cross-browser flows and `bin/verify guides`
for every command and edit in the guides. CI runs the guides on each pull request.

## What the examples taught us

The scaffold uses the same `LoadViews` and `BindActions` calls as Campfire.
Changing one handler no longer means replacing a registration helper.
The generated controller is 66 lines, or 68 with optimistic locking. A list of
parents adds an `editor` method.
A separate `find` keeps a richer Show result out of the form’s record type.

Stockroom uses [FormPagesWith](../examples/store/web/controllers/products_controller.go)
to localize its editor on both display and rejection. The stale path now
performs one extra lookup to recheck access. A missing record ends the request
before rendering. Stockroom keeps its localized version errors and notices.
Campfire’s [room form](../examples/campfire/web/controllers/rooms/room_forms_controller.go)
checks which people are still eligible and handles direct rooms separately.
It shares form targets and page rendering while retaining that policy.

The generated shop and Stockroom build one application controller in the
router and pass it into resource registration. Both serve a fingerprinted
stylesheet. Adding an asset leaves the request test setup alone. The scaffold
also follows Stockroom’s input mapping. Add a writable column to one
`apply` method to change both create and update.

A request-only checkbox used to need a custom editor type, a controller field
and a partial. [Form.Checkbox](../web/form.go) replaces all three with one call
and issues no query. The choice arrives as `item[notify]` with the other fields.
A malformed value now returns 422 beside the box instead of a bare 400.

Generated tests save through the real form, then compare the edit page with what
they submitted. That adds one GET per write and catches an `apply` method that
forgets a column. A `references` field first creates its parent through that
parent's own example, so generate the parent resource before the child.

A public page can tell who is visiting. Authentication adds a `session` filter
that loads the visitor and a `sign_in` filter that requires one. Skipping only
`sign_in` costs the session lookup on public pages. Skip both to avoid it.

A generated input has one `Save`. It accepts the database or a `record.Tx`, so
[SaveAndNotify](../cmd/grail/testdata/item_notify.go) reads the same for every
resource. The former `SaveTx` skipped the savepoint. After a duplicate it returned
an ordinary validation error on a PostgreSQL transaction that rejected every later
query. A nested save now costs a savepoint and its release. Creating a record
without references or unique fields still writes directly. If you add a database
constraint to one, wrap a save that may fail in its own `record.Transaction`.

A controller can add its own errors before or after `in.Validate()`. The form
keeps both, and `f.OK()` checks them together.

## From the shop to inventory

[TestNewApp](../cmd/grail/new_test.go) runs [the inventory edits](../cmd/grail/evolution_test.go)
before and after authentication, then generates another resource. It adds a
versioned Item alongside Product so the earlier customizations keep running.

- [The editor](../cmd/grail/testdata/inventory_controller.go) reads categories once per display. It calls `Form.Select` and keeps the generated page. [Request tests](../cmd/grail/testdata/inventory_requests.go) change the choices before a bad count and again before a stale update. The heading uses the row already fetched for access checks while the field retains the submitted name.
- Show loads the five newest deliveries and checks the user’s staff flag for the button. [Restock](../cmd/grail/testdata/restock.go) checks it again inside the write transaction. The request tests cover denial, redirect and frame replacement.
- Generate a [worker](../cmd/grail/scaffold/worker.tmpl), register a stock poll in [queues.go](../cmd/grail/scaffold/queues.tmpl) and check startup without a reset key. Authentication adds mail and leaves the stock poll in place. [The worker test](../cmd/grail/testdata/inventory_worker.go) exercises password mail, low-stock delivery and rollback.

## Fresh reader rehearsal

Give a fresh reader the public guides and the following brief. Keep framework
source out of the exercise and record where the reader needs help.

- Give products categories. Select one in New and Edit. Reject an invalid count and a stale edit after the available categories change.
- Show the five latest deliveries. Add a staff-only restock action that responds to a frame and an ordinary request.
- Enqueue a low-stock notification with the write. Run it alongside password mail and prove rollback sends neither a notification nor a stock change.
- Generate another resource and run the earlier request tests unchanged.

Compare the reader’s changes with the automated exercise afterward.
Record any point where the guides alone did not explain the next edit.
