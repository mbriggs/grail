# PostgreSQL Campfire regression fixture

This prototype preserves PostgreSQL regression tests during the port.
For the application, see [Campfire](../../examples/campfire/README.md).

Use a fresh database if switching from the previous [job migrations](../../job/README.md#postgresql-jobs).

This example ports 37signals’ Campfire one user interaction at a time. You can set up the installation, add an avatar, enter the first room, invite members, manage rooms and start direct conversations. Room members can post, edit, delete and search messages. Live updates use PostgreSQL and Action Cable with a Server-Sent Events fallback.

Open **Custom emoji** from a room to add or remove images. Members can remove their own emoji. Administrators can remove any emoji and restrict uploads under **Invite people**. Type `:` in a message or boost to find an emoji. Use the arrow keys to choose one, Enter or Tab to insert it, and Escape to dismiss the menu. You can also type a complete shortcode such as `:wave:`. Code blocks and inline code keep the literal text.

## Run locally

Use Go 1.27 or newer, PostgreSQL 14 or newer and matching PostgreSQL client tools. Run from the Grail root with a dedicated, empty development database name.

```sh
cd internal/campfirepg
export DATABASE_URL=postgres:///grail_campfire_development
go run ../../cmd/grail db:prepare
go run .
```

Open [Campfire](http://127.0.0.1:3001/). The first completed setup creates the only administrator so far. Use local test credentials. The server binds to loopback. No Redis, Ruby or JavaScript build step is needed. This is a development example with a new PostgreSQL schema. Existing Rails databases and login cookies are incompatible.

Run `go run . worker` in a second terminal to deliver per-user unread notices. The page also reloads authoritative state on browser refresh and room invalidations. Without a worker, queued notices accumulate.

When email verification is disabled, invitation signup allows ten submissions per client IP every three minutes. This budget is separate from sign-in and email verification.

The development server generates a new stream signing key on each start. Set `CAMPFIRE_STREAM_KEY` to the same dedicated secret on every server to keep stream names valid across restarts and replicas. Use a randomly generated value of at least 32 bytes. The environment value is used verbatim.

Opening a protected page while signed out returns you there after a
successful sign-in or password reset in the same browser.
The same rotating key signs a separate, short-lived
`return_to` cookie. It contains the local path and query in readable
form. Keep secrets out of those URLs. Only GET requests marked as
document navigations can set the destination. The last such page wins
across tabs. Without a valid destination, sign-in goes to the home page.

To rotate keys across replicas, first deploy the new secret as `CAMPFIRE_FALLBACK_STREAM_KEY` everywhere. Swap the two values to switch signing to the new secret. Both phases accept subscriptions from pages rendered with either key. Remove the fallback when older pages can be required to reload. Stream tokens have no time-based expiry. Retirement affects new subscriptions, including reconnects. Session and membership checks still run independently. A fallback requires a distinct current key. Both use Turbo’s JSON and SHA256 settings. See the [WebSocket rotation test](notices_test.go).

For a reverse proxy, set `CAMPFIRE_ORIGIN` to the public origin (for example `https://chat.example.org`) on both server and worker. Invite pages and mail use this setting and default to the loopback address above. Configure `GRAIL_TRUSTED_PROXIES` on the server using the [forwarding and cookie rules](../../web/README.md#reverse-proxies). HTTPS sessions now use host-prefixed cookies. Sign in again and reload old forms after upgrading.

1. Enter a name, email address and password. Optionally select a PNG, JPEG, WebP or GIF. The request limit is 6 MiB and images are limited to 16,384 pixels per side and 16 million pixels total (8 million for 16-bit PNG).
2. Save to enter **All Talk**. Visiting `/first_run` again redirects home.
3. Sign out. Try an incorrect password, then sign in with the original one.

## Edit your profile

Open **Profile** in the room header. Edit your name, bio or avatar without
a password challenge. To change your email or password, supply the current
password. A password change rotates this browser's session and signs out
other devices. Existing installations need to run the migration for `users.bio`.

## Recover a password

Apply the latest migrations and choose **Forgot your password?** on the
sign-in page. Submit an active member's email. From this directory, with
the same database and public origin configured, run these commands.

```sh
go run . work campfire.password_reset
go run . mailbox
```

Open the link in the captured message within 15 minutes of delivery.
Saving the new password revokes all existing sessions and links. The
mailbox is for local testing and stores links in plain text. Setting
`CAMPFIRE_MAIL=off` disables the reset endpoints and worker handler.

## Invite another member

1. In **All Talk**, open **Invite people**. As administrator, enable **Verify email addresses** and save settings to exercise the mail flow. Leave it unchecked to allow direct signup.
2. Copy the join link and open it in a private window. With verification enabled, request a link using a test address.
3. In another terminal, from this directory with the same DATABASE_URL, run the worker and read the mailbox.

```sh
go run . work
go run . mailbox
```

4. Open the emailed link in the private window and finish signup. The new member joins every open room. Members can copy the link. Only administrators can replace it or change verification settings.

Run `go run . work` to drain ready jobs or `go run . worker` to keep polling until SIGTERM or interrupt. Use `grail jobs:processes` to inspect [supervised services](../../job/README.md#supervising-workers-and-schedulers). The one-shot drain runs without registration. By default, both commands use global job priority across enabled queues. Run `go run . worker campfire.verification campfire.destroy_room` to prefer verification mail, or `go run . work 'campfire.destroy_*'` to drain only room cleanup. `CAMPFIRE_MAIL=off` leaves queued mail untouched. See [queue selection](../../job/README.md#selecting-queues). Mail stays in PostgreSQL in plain text, including the links. Use test addresses only. Verification links expire after 24 hours and can be used once. Replacing a join link invalidates pending requests and previously delivered links. An existing active member receives a sign-in link instead.

To trace a queued room deletion, match the response's `X-Request-ID`
to `request_id` on worker attempts and error reports. Campfire assigns
the ID on the server. Cleanup retries keep it even after the browser
disconnects.

Run `go run . scheduler` alongside `go run . worker` for ongoing cleanup. The [scheduler](maintenance.go) uses [Solid Queue schedule phrases](../../job/README.md#recurring-tasks) for both cleanup tasks. They compile to the same cron expressions as before, preserving the next scheduled times. The scheduler can enqueue both tasks concurrently when they are overdue. Every five minutes a [recurring enqueue hook](../../job/README.md#recurring-enqueue-hooks) checks the cable and connection expiry indexes. When both are clear it advances the schedule without inserting a job. Otherwise it queues `campfire.trim_cable` to remove up to 500 cable messages older than a day and 500 expired presence or typing records. A full batch queues another cleanup transaction. Topic positions are retained.

At minute 12 of each hour the scheduler queues `campfire.cleanup_verifications`.
Each transaction deletes up to 500 expired verification records, 500 expired
password reset links and 500 completed schedule markers older than seven
days. When any batch fills, the same job resumes immediately in a new
transaction. A row held by another writer can wait until the next hourly
run. Expired links are rejected even when cleanup is offline. Inspect the schedule with `go run ../../cmd/grail jobs:recurring`.

For independent admission and recovery, run `go run . dispatcher` after migrating the database. This optional [dispatcher](../../job/README.md#dedicated-dispatcher) admits due jobs with concurrency limits across queues and checks for missed promotions and stalled batches. It can free a waiting verification for delivery while workers are offline. A worker still delivers the message. Inspect the service with `grail jobs:processes`.

The worker checks for [blocked jobs with free or expired slots](../../job/README.md#recovering-blocked-jobs) across queues. Its queue filters still control which handlers run.

Verification jobs use a [per-recipient concurrency limit](../../job/README.md#concurrency-across-workers). Request two links for the same address before running the worker. Run `grail jobs:status campfire.verification` to see one ready job and one blocked job on an otherwise empty queue. Draining the queue delivers both messages.

Setting `CAMPFIRE_MAIL=off` **bypasses email verification** even if enabled on the account. Use this only to try the local no-mail flow.

## Exercise room access

1. With both browser sessions signed in, choose **New room**, then **Choose a closed room**. Keep only yourself selected, name the room and create it. Refresh the other session to check that the room is absent.
2. Choose **Edit room**, add the other person and save. Refresh their room list. Changing to an open room grants access to everyone, including future signups. Only a creator or administrator who belongs to the room can edit it.
3. Select **New conversation** in each session and choose the other person. Both browsers reach the same URL. The conversation stays private to those participants. Either participant can delete it for everyone.
4. As administrator, open **Invite people** and restrict shared room creation. Members can still start direct conversations.
5. Deleting a room removes access immediately. Run `go run . work` to remove the room row and drain any verification mail.

## Try room preferences

Open **Notifications** in a shared room. Choose **Off and hide from sidebar** and save. Other tabs for your account should remove the room from the sidebar. The back link still opens the room, where you can restore it by selecting **Mentions only**. Direct conversations offer **All messages** and **Off**. These preferences do not enable outbound push delivery.

To exercise failed edits, clear the selection in a closed room and submit. The form keeps your draft and shows the validation error. The stored membership stays unchanged until a valid submission succeeds.

## Try messaging

1. Open the same room in both sessions. Start a draft in one window and watch for the typing indicator in the other. Then send a message from the other. Incoming changes preserve the draft.
2. Click the timestamp to open a permalink with up to 40 earlier and 40 later messages. Click **Edit** to revise or delete a message. Authors and administrators can do this in rooms they belong to.
3. Switch one browser to a different room. Send another message from the first browser and watch for the unread dot in the other window. Opening the latest page and scrolling to the bottom clears it. Search and history views leave it in place.
4. Search the room for words in the message. All words must match. PostgreSQL indexes committed edits automatically. Choose **Search all rooms** to search across your current memberships. After running `grail db:migrate`, the app stores your ten most recent distinct submissions in plain text. Opening a result URL leaves history unchanged. **Clear recent searches** removes only your history.
5. Select text and try bold, italic, underline, strikethrough, a list, a code block or an HTTP(S) link. Paste a table and check its headings after reload. JavaScript enables formatting, live updates and read acknowledgements. Without it, editing saves plain text.
6. Attach one file up to 5 MiB. The caption is optional. A blank caption makes the filename searchable. Editing keeps the file unless you replace or remove it. Try opening the download URL from a session outside the room.
7. Open a picture in the room. **Download** saves the original. **Share** appears when the browser supports sharing that file type. If the download outlasts the browser’s permission to open the share sheet, tap again. Escape closes the preview and drops any pending retry.
8. Send an MP3 to a room. Use **Play**, drag the position slider and pause. The filename link always downloads the original, including when the browser cannot decode the file.

New JPEG previews honor Exif rotation and reflection. Downloads retain the original bytes. Upgrading leaves existing PostgreSQL previews unchanged. Edit the message and attach the same original again to replace an old preview.

The demo stores files in PostgreSQL. It prepares a PNG preview for decodable JPEG, PNG, GIF and WebP images within the avatar dimension limits. Other files remain downloadable. Video posters, transcoding, inline embeds and mentions are still ahead. The message body limit is 32 KiB including markup. The total request limit is 6 MiB. No background worker is needed to post files.

## Repair room counts

The web server checks the message counter trigger before accepting requests. A healthy startup only reads the PostgreSQL catalog. If the trigger is missing, disabled, replica-only or partially defined, Campfire restores it and recounts every room in one transaction. Startup fails if the check or repair takes longer than 30 seconds.

For one room, run `go run . rooms:recount 42` with its ID. This locks only that room for the repair, waits for active message writers and reports the resulting count. It requires a working trigger.

Run `go run . rooms:recount` after an import that bypassed triggers or a manual count change. It checks even rooms with no messages and reports how many counts changed. It preserves room activity timestamps. A recount temporarily blocks writes to rooms and messages and retries lock conflicts until it succeeds or you interrupt it. Schedule large repairs during a quiet period.

Use the table owner for trigger repairs, with permission to create functions in `public` if the trigger function is missing. With a restricted web role, run the command with the migration role before restarting. The check verifies the trigger definition and function identity. It cannot detect changes inside an existing function body.

## Follow the code

- [chat/first_run.go](chat/first_run.go) creates the account, administrator, optional avatar, initial room, membership and session in one transaction.
- [chat/attachment.go](chat/attachment.go) coordinates the [rich text parser](../../richtext/content.go), [file preparation](../../storage/file.go) and transactional writes. [web/files.go](web/files.go) handles multipart forms and downloads.
- [chat/message.go](chat/message.go) scopes queries and locks writes. [web/events.go](web/events.go) checks stream access and [messages.js](web/assets/messages.js) refreshes the room and sidebar.
- [chat/administration.go](chat/administration.go) handles membership changes, authorization and deferred deletion. [chat/direct.go](chat/direct.go) resolves an exact participant set across simultaneous requests.
- [chat/invitation.go](chat/invitation.go) checks the invitation and grants open-room memberships. [chat/verification.go](chat/verification.go) queues requests and captures mail.
- [chat/session.go](chat/session.go) verifies credentials, rechecks them under a lock and resumes active users. [chat/room.go](chat/room.go) limits navigation to current memberships.
- [web/routes.go](web/routes.go) assembles the handlers and embedded templates. [ApplicationController](web/application.go) requires a session for profile actions, sign-out and [room navigation](web/rooms.go). Campfire remembers the room only after the whole page renders. [Sessions](web/sessions.go) exempts the sign-in page and credential submission. Direct HTTP handlers call the same session lookup.
- [Room settings](web/administration.go) uses the same permitted name field for rendering and submission. Only the route selects the room kind. The controller reloads eligible members before redisplaying a rejected form.
- [Messages](web/messages.go) validates room and message IDs after authentication. The timeline checks membership before answering a conditional GET. Full pages, Turbo frames and stream responses use the view revision pinned at dispatch. Attachment downloads stream directly.
- [grail.json](grail.json) assigns records to `chat`. Only [chat/records.gen.go](chat/records.gen.go) is generated. Run `go run ../../cmd/grail db:generate --check` to check for schema drift.

## Test

From this directory set `GRAIL_TEST_URL` to a maintenance database on a disposable PostgreSQL cluster. The role must be able to create databases. Each integration test creates, migrates and drops its own database.

```sh
GRAIL_TEST_URL=postgres:///postgres go test -race -count=1 ./...
```

Paste formatted text or a table into the composer or edit field. On the live timeline, pick, paste or drop files into the room. Use the removal buttons to adjust your selection. A single file can have a caption. With multiple files, each gets its own message and any text goes into a separate message. The outbox holds up to eight messages including pending and failed sends. You can restore or dismiss each failed upload separately.

Run `grail db:migrate` before deploying the boost-enabled timeline. Open **Actions** on a room message to copy its link, download its file or edit it if you have permission. Choose a reaction or **New boost** to add up to 16 characters. Select your own boost to reveal **Delete this boost**. Escape returns focus from the menu to **Actions**. Choose **Reply** to quote a message with the author’s name and a link to the original. Edit the quote or type underneath it before sending.

Run `grail db:migrate` before enabling file replies. A quoted upload shows its filename or image preview in the same room. The reply stores a signed reference. Replacing or deleting the original makes the old reference unavailable on the next render. Rolling back the file reference migration preserves the bytes but invalidates these references even after reapplying it.

On desktop, Enter sends a quick reply and Shift+Enter starts a new line. Expand **Rich text** to use Enter for line breaks. Control+Enter or Command+Enter sends from either mode. Up in a blank live composer opens your last visible message for editing. Escape leaves the edit page without saving. On a touch device, use **Send**.

To run all browser scenarios, install Node, Chrome and playwright-core. Set `GRAIL_PLAYWRIGHT` to the absolute directory of the playwright-core package and run `go test -count=1 -run '^Test(LiveBrowsers|Browser.*)$' .` with the maintenance URL set. They cover [password recovery](testdata/password_reset.mjs), [typing and reconnects](testdata/live.mjs), [scroll position and missed updates](testdata/reconcile.mjs), [overlapping sends](testdata/sending.mjs), [file uploads](testdata/uploads.mjs), [picture sharing](testdata/sharing.mjs), [audio playback](testdata/audio.mjs), [quoted replies](testdata/reply.mjs), [clipboard and formatting](testdata/paste.mjs) and [composer shortcuts, edits and deletion](testdata/composer.mjs).

The [setup](campfire_test.go), [invitation](invitation_test.go), [room](rooms_test.go), [message](messages_test.go) and [media](media_test.go) tests compare recorded Rails traces and also exercise failure paths and concurrency. Without the maintenance URL the database cases skip. See [PORT.md](PORT.md) for the reference revision, comparison procedure and planned work.

## Attribution

Adapted from 37signals’ ONCE Campfire. The original [MIT license](MIT-LICENSE) accompanies the port. The SVG icons, lanyard, default avatar, Campfire icon and oversized PNG fixture come from the reference checkout. The HTML templates, CSS and preview script are adapted for Go.

## Action Cable clients

With the PostgreSQL hub enabled, the server also accepts the [Action Cable JSON protocol](../../actioncable/README.md) at `/cable`. Set CAMPFIRE_ORIGIN to the browser’s exact public origin. A signed-in browser can subscribe with `{channel: "RoomChannel", room_id: 1}`. The server sends a `"refresh"` message on subscription and on room or user changes. Fetch the authorized page to update the view. A lost membership rejects that subscription. Signing out asks every socket for that session to disconnect without reconnecting. Other sessions remain active. If publication fails, the deleted session still prevents a new connection and the socket rechecks session validity every minute.

The browser uses `RoomMessagesChannel` with a signed stream name when a signing key is configured. The server verifies the Turbo signature and derives the room from the signed GlobalID. It checks the current session and membership independently. The generic `Turbo::StreamsChannel` accepts only the shared rooms sidebar or the authenticated user’s own sidebar. See [stream authorization](web/streams.go) and [revocation tests](notices_test.go). The signed channel sends Turbo append, replace and remove actions for the latest messages. Create and delete also accept `text/vnd.turbo-stream.html`. The browser keeps the composer mounted and refreshes authorized HTML on subscription, membership changes, historical views and conflicting updates.

The browser uses one WebSocket per room page. If it closes unexpectedly, the page falls back to Server-Sent Events for refreshes while retrying the socket. Presence and typing resume after reconnection.

- `PresenceChannel` takes a room ID. Subscribe or send `present` to clear the unread marker. Send `refresh` to renew presence without clearing unread messages. Send `absent` or unsubscribe to release a tab. The browser follows the latest visible timeline at the bottom, renews every 50 seconds and debounces visibility changes for five seconds.
- `UnreadRoomsChannel` emits `roomId` and `at` for the signed-in user. The `campfire.broadcast_unread` queue selects up to 256 recipients per transaction, then saves a [cursor](../../job/README.md#resumable-jobs) on the same job if needed. Imports skip notifications. The browser ignores notices older than a read receipt.
- `ReadRoomsChannel` follows the authenticated user's room reads across tabs. Each message contains `room_id` and `at` in seconds since the Unix epoch.
- `TypingNotificationsChannel` takes a room ID and accepts `start` and `stop`. The server supplies the user's ID and name. The browser ignores its own typing messages and expires indicators after five seconds.

[Room visits](chat/presence.go) use an unlogged PostgreSQL table. One lease per subscription prevents a late disconnect from removing another tab. An unclean PostgreSQL restart clears this transient state. A stalled client stops counting as present after 60 seconds even if cleanup is offline.
