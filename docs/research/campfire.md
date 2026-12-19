# Campfire feature review

This pass revisits the workflows covered through the [browser
checks](../../COVERAGE.md#campfire-case-inventory). It precedes the final
[file-by-file comparison](../roadmap.md#final-phase--read-both-campfire-applications-end-to-end).
Each row asks what an author must coordinate to make one change.
Controller names refer to `app/controllers` and helper names to `app/helpers`. Read
Rails paths under `../once-campfire` at `8a58768a38d3` and Go paths under
[examples/campfire](../../examples/campfire). The case maps link the
[boot, library, channel and application tests](../../examples/campfire/testdata).

For each change, ask what another app would have to repeat. Check the
cost of the code, the decisions across the whole feature and who should
own them. Recheck these boundaries as the comparisons below change.

| Recurring work | What Grail should handle | What varies by application |
| --- | --- | --- |
| Boot, jobs and recovery | Shutdown, checkpoints, scheduling and retry mechanics | Process isolation, recovery commands and which deliveries can safely repeat |
| Registration, sign-in and account changes | Form binding, upload parsing, cookie handling and rate counters | Which fields to accept, when to challenge and whose attempts to count |
| Routing, rendering and editing | Path construction, template checks, fragment invalidation and response handling | Public URLs, shared card content and how the composer reconciles a lost reply |
| Live delivery | Subscription order, session rechecks and transactional batch publication | Room access, presence lifetime and who needs a sidebar refresh |
| Browser tests | Request and form helpers that work across test runners | Browser launch options, device requirements and which worker delivers a test message |
| Search, mentions and media | Binding queries, verifying references, parsing markup and decoding files | Searchable text, visible identities, retention and attachment limits |

Use a second application to check a proposed simplification. If it still
has to know the same ordering rule or repeat the same declarations, the
work has only moved. Shared path segments in Campfire remain a candidate
for that check across routes, workers and imports.

## Running the application

| Change | Rails Campfire | Grail cost and decision |
| --- | --- | --- |
| Add a browser scenario | `test/application_system_test_case.rb` configures Selenium once through Rails `ActionDispatch::SystemTestCase.driven_by` | [Campfire’s test helper](../../examples/campfire/testdata/browser.mjs) resolves Playwright and selects the browser for web and worker tests. Each script still owns its contexts and cleanup. Search needs the back-forward cache and push needs a notification setting. Keep those options with the scenarios. Applications using other drivers need neither Node nor this repository’s test environment. |
| Start HTTP and workers, then recover a backup | `bin/boot`, `config/database.yml`, `lib/rails_ext/sqlite_wal_checkpoint.rb` | `main.go` and `cmd/worker` both call `internal/boot.Database`. Keep file selection and migration checks there. The CLI owns process shutdown and the SQLite adapter owns checkpoints. Restoring the database also restores queued work, so the operator must reconcile external deliveries. |
| Start against a migrated database | Rails checks pending migrations through `ActiveRecord::Migration`. Campfire also runs `Room::MessagesCount.ensure!` | Campfire and [generated shops](../../cmd/grail/scaffold/database.tmpl) call `migrate.CheckedSQLitePath` before opening the pool. Each app supplies its path and embedded files. Grail checks those and the checkout together. The app still chooses its checkpoint policy. |
| Repair a lost counter trigger | `app/models/room/messages_count.rb` and `test/models/room/messages_count_tasks_test.rb` cover table rebuilds and schema loads | Grail already preserves triggers in SQL snapshots. Only Campfire knows which counts need rebuilding. `db/counts.go` uses the migration’s SQL and rechecks under the writer lock. Both processes enter through the same boot function (D118). |
| Reset a password without mail | `script/admin/reset-password` | `cmd/reset-password` reads the new password from stdin. The accounts package owns credential and session changes. Keep this separate from HTTP and outbox setup so an operator can recover either one. |
| Isolate a slow job or retry a failed import | `config/resque-pool.yml`, `app/jobs`, `app/models/import/writer.rb` | Register the poll in `cmd/worker/main.go`. Imports, webhooks and transcoding each get a process entry. Keep retry identity and progress in `chat/import_job.go`, format parsing in `imports`. A new archive format should leave the worker and controller unchanged. |
| Change room cleanup or banned-content removal | `app/jobs/room/destroy_job.rb`, `remove_banned_content_job.rb` | `chat/destroy_room.go` and `chat/moderation.go` own different deletion policies. Only removal that leaves a live room needs the worker’s shared message renderer. Avoid a second set of worker templates. |
| Change push delivery or bot retries | `app/models/room/message_pusher.rb`, `app/jobs/bot/webhook_job.rb`, `lib/web_push` | `chat/notifications.go` and `chat/webhooks.go` choose recipients and retry outcomes. Keep device expiry and bot replies separate. Connection reuse and address checks belong to `webpush` and `publichttp`. No application pool or redirect policy per job. |
| Add a script, change proxy trust or report a failed request | `app/controllers/concerns/inline_script_hashes.rb`, `lib/rails_ext/log_scrubbing_formatter.rb` | `web/routes.go` sets the script and proxy policy. Use the shared asset root and route-pattern reporting. Public assets stay outside session handling. A new token-bearing route should require no new log scrubber. |

## Accounts and access

| Change | Rails Campfire | Grail cost and decision |
| --- | --- | --- |
| Add a signup field | `first_runs_controller.rb` and `users_controller.rb` each permit fields | `accounts/setup.go`, `web/registration.go` and the form must agree. First run and joining share parsing and avatar handling. The verified invitation must keep its proven address. Both create actions now call `register` directly. One shared field list grants email only for unverified input. The three files grew by one line, but a change no longer requires tracking two filter registrations and a controller field. |
| Change sign-in, return paths or session transfer | `app/controllers/concerns/authentication.rb`, `sessions_controller.rb`, `sessions/transfers_controller.rb` | `accounts/authentication.go` owns session lifetime. `web/application_controller.go` and `web/sessions.go` handle browser state. Transfers check the password revision and recheck expiry after waiting for a writer. Test forwarded requests whenever the origin policy changes. |
| Change verification or recovery mail | `app/mailers`, `users/email_verifications_controller.rb`, `sessions/password_resets_controller.rb` | Change copy in paired `accounts/account_mailer` views. `accounts/mail_links.go` owns expiry. `allowAttempt` and `allowMail` share thresholds but require distinct scopes. As in `lib/rails_ext/email_settings.rb`, one place decides whether mail is enabled. The web server and worker read `internal/settings.Load`. Only the worker opens delivery. Like Rails `UsersMailer`, issue the link at delivery so queue delay consumes none of its lifetime. Grail owns retry scheduling. Campfire chooses the lifetime and checks the invitation again. Rails checks queued mail with `assert_enqueued_email_with`. Two browser flows share `browserInbox` to run the worker and follow the delivered link without a test endpoint. |
| Edit a profile or avatar | `users/profiles_controller.rb`, `app/models/user/avatar.rb` | `web/profiles.go` selects fields and reuses registration’s avatar conversion. `accounts/profile.go` decides when to challenge and rotate credentials. Keep optional fields distinct from explicit clears. A thumbnail change should affect both forms together. |
| Change browser appearance | `color_scheme_controller.js` restores a cookie on page changes | `web/assets/color-scheme.js` restores the choice on Turbo navigation, visibility changes and page restores. Keep the cookie values and theme colors together in Campfire. The browser can switch schemes without a profile write. |
| Change directory visibility or autocomplete | `accounts/users_controller.rb`, `autocompletable/users_controller.rb`, `lib/rails_ext/sqlite_unicode_casefold.rb` | `accounts/people.go` owns directory scope. `web/mentions.go` asks for suggestions in a particular room. Keep these distinct visibility checks. Changing Unicode matching should require no HTTP or SQLite connection setup. |

## Conversations

| Change | Rails Campfire | Grail cost and decision |
| --- | --- | --- |
| Filter people while creating a room | `rooms/{opens,closeds}_controller.rb` select active users. Both forms show search above 20. | `chat_directory` supplies active people. Both forms use `roomForm.FilterPeople` and `room-people.js`. Filtering hides rows without dropping checked names. Grail handles the repeated IDs with `web.FormIDs`. Campfire decides who belongs in the list and when to offer search. |
| Change the room URL | `config/routes.rb` supplies helpers to the sidebar, import quotes, `Webhook` and `Room::MessagePusher` | `internal/paths` shares the room and message segments with the router, push, webhooks and imports. One bot path builder serves commands, pagination and delivery. The extra file keeps background jobs independent of the web package. Templates call named helpers for the room and creation forms. A path change still needs a plan for links already sent or stored. |
| Add a room setting or change sidebar order | `app/controllers/rooms/{opens,closeds,directs}_controller.rb`, `users/sidebars_controller.rb` | `web/room_forms.go` shares the form and binds allowed actions by kind. `chat/room_settings.go` checks membership. Keep direct recency in the database and locale ordering in the browser. Boosts reuse `broadcastChange` so the ordering rule has one owner. |
| Catch a logout during socket setup | `ApplicationCable::Connection` rechecks sessions every minute because a socket may miss a disconnect during registration | `web/channel.go` supplies the remote identity and a session check. Action Cable runs that check before welcome and on the heartbeat schedule. The channel still owns room membership, which can change independently of the login. |
| Refresh unread rooms | `Message::Broadcasts` queues one job to publish to private user streams | `chat/presence.go` chooses recipients. The SQLite cable batch joins the post transaction, so failure rolls back the post. Authors need no second retry policy or queue. Grail can batch any topics without knowing what unread means. |
| Add a live room event | `app/channels/room_messages_channel.rb`, `lib/rails_ext/room_streams_are_authorized.rb` | Reuse the room stream, renderer and existing subscription. A new audience requires a channel entry in `web/channel.go`, a membership check and browser subscription. Presence additionally owns visit cleanup. Avoid a channel per action. |
| Change posting, editing or history | `messages_controller.rb`, `app/models/message/{broadcasts,pagination}.rb` | `web/messages.go` binds the input and templates. `chat/messages.go` rechecks membership and commits the rendered event with the write. Keep the ID tie-breaker for simultaneous posts. Review repeated view and action declarations together when changing a response. |
| Change the message card | `messages/_message.html.erb`, `MessagesHelper#message_fragment_cache_key` and the collection cache | Change `messages/_message.html.grail` once for history, detail and append. The fragment digest tracks partial edits. `Post.PresentationKey` includes the loaded author and boosts. Keep viewer controls outside the shared card so workers can render it with no session. A new helper must work with `ApplicationHelper` alone. |
| Confirm a post after losing the HTTP reply | `app/javascript/controllers/messages_controller.js`, `messages_helper.rb` | `web/assets/composer.js` matches pending posts by author and client ID. The shared `messages/_message` partial carries both on live cards and history. Keep the client ID stable on edit so reconnect needs no second lookup or receipt table. Use the database ID to address the actual message. |
| Change searchable text | `app/models/message/searchable.rb`, `searches_controller.rb` | Change extraction in the message writer and rebuild existing documents via `cmd/reindex`. `chat/search.go` owns matches and `accounts/search.go` owns personal history. Keep these lifetimes independent. Include caption clearing, replacement and deletion in the same check. |
| Change who can see a mention | `Message::Mentionee` filters Action Text attachables through current room users | `chat/mentions.go` resolves signed references for the current room in batches. Keep this decision in chat. The editor, timeline and notifications need current membership, while search must never index the name. Ordinary text requires no lookup. |
| Add a custom emoji, mention or link preview | `custom_emojis_helper.rb`, `lib/rails_ext/action_text_attachables.rb`, `app/models/opengraph` | `chat/shortcodes.go`, `chat/mentions.go` and `chat/preview.go` resolve different data. Keep public emoji, membership-bound names and remote metadata distinct. Reuse `richtext` for markup and verify output in cached, edited and live cards. |
| Accept a new attachment format | `app/models/message/attachment.rb`, `app/jobs/message/transcode_video_job.rb` | `chat/files.go` owns original bytes and access. `chat/media.go` publishes derivatives and repairs old posts. Keep decoding and download rules in `storage`. As in `config/initializers/max_attachment_size.rb`, browser, bot and import limits come from one setting. Keep `internal/settings` separate from database startup so backup and password recovery can run without chat or valid delivery settings. |
