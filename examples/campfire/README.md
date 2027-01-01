# Campfire

Campfire is a SQLite port of [Once Campfire](https://github.com/basecamp/once-campfire/tree/8a58768a38d3a6e77cdedcf4a0d39fef66e0fe93).
The Rails application defines the expected behavior. Start with an empty
database from this directory.

```sh
bin/grail db:prepare
bin/grail db:generate --check
go test -race ./...
bin/grail server --worker ./cmd/worker
```

The launcher, web process and worker use `db/development.sqlite3` by
default. Set `GRAIL_ENV` before preparation and startup to select another
file. For example, `production` uses `db/production.sqlite3`. Set
`GRAIL_SQLITE_PATH` to an absolute path in every process when using a
persistent volume or an existing file. It takes precedence.

Build the SQLite-only server and worker with
`go build -o bin/ . ./cmd/worker`.
Check their linked modules with `go version -m bin/campfire bin/worker`.

One terminal runs HTTP, Cable and the [worker](cmd/worker/main.go).
The worker handles cleanup, imports, webhooks and media preparation.
Ctrl-C stops both processes. For separate supervision, run the server
without `--worker` and start `go run ./cmd/worker` in a second terminal
with the same database and environment.

Set `JOB_CONCURRENCY` to choose how many default jobs the worker can
run at once. By default it uses half of Go’s available parallelism
(`GOMAXPROCS`), rounded up. Start with `JOB_CONCURRENCY=1` on a small
host. SQLite still serializes writes. Transcoding, webhooks and imports
are separate so a long video cannot hold up notifications. Webhooks reach four
bots at once, and each bot gets one message at a time. Messages queued by a
version from before 2027 don't have that limit, so a bot can get several of them
at once right after the upgrade.
Run `go run ./cmd/worker check` to validate the configuration.

In a Linux container, use an init process such as Docker's `--init`.
Grail waits for its web and worker processes. PID 1 must reap any
children they leave behind.

For a new deployment, generate keys once in a private directory
outside the checkout. The command refuses to overwrite an existing file.

```sh
go run ./cmd/generate-secrets "$HOME/campfire.env"
```

Transfer the values to your deployment secret store. Set
`GRAIL_ENV=production` and supply the same `SECRET_KEY_BASE` to every
web process. Set `GRAIL_ALLOWED_HOSTS` to the public host names and
`GRAIL_TRUSTED_PROXIES` to the TLS proxy CIDRs. For push notifications, give both processes
`VAPID_PUBLIC_KEY` and give only the worker `VAPID_PRIVATE_KEY` and
`VAPID_CONTACT`. Leave both VAPID keys unset when push is disabled.
Campfire reads environment variables. It never loads the file itself.
Campfire derives separate keys for flash cookies and room stream names.
Changing the secret discards pending alerts and requires open tabs to
reload before reconnecting. Membership is checked on every subscription.

In development, `bin/grail server` supplies
[a saved key](../../cmd/grail/README.md), so open rooms reconnect after a
rebuild or restart. If you start Campfire another way with `GRAIL_ENV` unset,
`development` or `test`, it generates temporary keys when you omit the
secret. Other environments require one.
A configured value must contain at least 32 bytes. Mail links use a
separate `RESET_KEY`.

Behind a [reverse proxy](../../web/README.md#reverse-proxies), set
`GRAIL_TRUSTED_PROXIES` to the proxy CIDRs. Preserve the public `Host`
including any nonstandard port. Campfire uses the request host and scheme
for invitation and transfer links. The worker uses
[`BASE_URL` or `TLS_DOMAIN`](#through-email) for account mail.
Use `/up` or `/up.json` for process health checks. Both work without
forwarding headers and leave the database untouched.

The web process reads `HTTP_READ_TIMEOUT` and `HTTP_WRITE_TIMEOUT`
(default 300 seconds each) and `HTTP_IDLE_TIMEOUT` (60 seconds). Use
positive whole seconds. Request headers have at most five seconds.
For large uploads, allow time in both the read and write budgets.
Go starts the write deadline after reading the request headers. Check
the reverse proxy’s limits too.

To show a startup screen while the web process is down, give the proxy
[public/502.html](public/502.html) as a standalone HTML response for
failed page GETs. Keep status 502 and set `Cache-Control: no-store`.
The browser retries the same URL after ten seconds. The file uses no
scripts or external assets. Keep writes and API requests out of this
fallback. The proxy needs its own copy outside the Go binary.

Campfire loads scripts from `/assets/` and registers `/service-worker.js`.
Keep uploads outside that directory. Setting `DISABLE_CONTENT_SECURITY_POLICY=true`
before startup disables the page policy. Downloads retain their sandbox.

The [registration form](web/views/authentication/registration/show.html.grail) uses a
[fingerprinted URL](../../web/README.md#public-assets) for its lanyard illustration.
When changing that image during a rolling deployment, serve both versions
until old pages have expired. The avatar script and stylesheet use stable
URLs. Keep them compatible with forms opened before the deployment.

Set `CAMPFIRE_RESPONSE_CACHE_MB` before launch to change the per-process
render cache budget. The default is 64 MiB, split equally between linked
message bodies and [shared message cards](../../web/README.md#shared-message-cards).
Use a whole number of MiB. Zero, negative and invalid values disable storage.
The server checks membership and loads the current author, body and
boosts before looking up a card. Files and signed inline attachments
bypass card caching. The page keeps its own viewer and session state.

Choose **Search** beside the message field. Submit words to search
your rooms and save the query. The newest 100 matches appear in message
order. Direct results list everyone in the conversation, including you.
Follow the room name to open a message in context. Press Escape
or choose **Clear search field** to reset the query without deleting
history. **Clear recent searches** removes your ten most recent queries
after confirmation. Visiting a shared search URL leaves history unchanged.
**Exit search** returns to the room selected when the page loaded, even
if you visit a different room in another tab. Opening the room checks
membership again.

The server and worker check the three room count triggers at startup.
After rebuilding the messages table, run `go run ./cmd/worker check`
with the deployment environment before reopening traffic. Missing or
changed triggers cause a full recount and replacement in one write
transaction. Healthy triggers require only a catalog read. For manual
changes to `rooms.messages_count` with intact triggers, run the
`UPDATE rooms` recount from the [migration](db/migrate/20261216224700_message_counts.sql)
in a maintenance window.

For an existing database, run `go run ./cmd/reindex` after applying
the message search migration or bulk importing messages. Use the same
`GRAIL_SQLITE_PATH` as the server. The command processes 100 messages
per transaction and is safe to repeat after interruption. New posts,
edits and deletions update the index in their own write transactions.
If a message fails to parse, the command reports its ID and rolls back
that batch. Earlier batches stay committed. Repair the message and rerun
the same command to rebuild from the current contents.

Open http://127.0.0.1:3000/ and register the first administrator. Keep
the listener on loopback during setup. The first successful visitor owns
the account. Set GRAIL_SQLITE_PATH to choose another database.

The server, worker and maintenance commands use [background WAL
checkpoints](../../record/sqlite/README.md#moving-checkpoints-off-the-writer).
Budget one additional SQLite connection per process and room for the WAL
to grow during imports and long reads.

The public sign-in page shows the account name and logo. Set
`SUPPORT_EMAIL` to a public mailbox to add a help link and version
badge. The badge uses `APP_VERSION`, then `GIT_REVISION`, then `0`.
Leave `SUPPORT_EMAIL` unset to keep both off the page. Once uses the
first administrator's email here. Grail requires an explicit choice
before publishing a contact address.

Campfire has its own Go module in the Grail workspace. Its `bin/grail`
launcher runs `go tool grail --sqlite` from the application directory.
To start a smaller app with sign-in and a job queue, follow the
[shop guide](../guides/web/content/authentication.md).

## Try Campfire on a phone

Register the administrator on loopback first. For a phone on your private
network, use an HTTPS proxy that supports WebSocket upgrades. If the proxy
connects from IPv4 loopback on a dedicated development machine, start
Campfire with the following command.

```sh
GRAIL_TRUSTED_PROXIES=127.0.0.1/32 bin/grail server --worker ./cmd/worker
```

Point the proxy at `http://127.0.0.1:3000`. Preserve the external host and
port, overwrite `X-Forwarded-Proto` with `https` and append the client IP
to `X-Forwarded-For`. Use the proxy URL on both devices. Once proxy trust
is enabled, direct requests from that address without forwarding headers
receive a 400 except for the health endpoints.

Check that the invitation URL starts with the same HTTPS host and port.
Open a room on both devices and post from one. The other should receive
the message without a refresh. See [touch input](#check-touch-input) for
the keyboard and sharing checks. Stop the proxy when finished.

## Try a busy room locally

From this directory, create a disposable database. The command refuses
existing files. Keep the server local. All demo users share the password
printed by the command.

```sh
export GRAIL_ENV=development GRAIL_SQLITE_PATH="$(mktemp -d)/campfire.sqlite3"
go run ./cmd/demo populate -users 10 -rooms 5 -messages 100
echo "$GRAIL_SQLITE_PATH"
bin/grail server --worker ./cmd/worker
```

Sign in as `admin@example.test` or `reader1@example.test` and open All Talk.
The totals include the administrator and All Talk. Each room starts with
searchable history. To watch new messages arrive, use the printed path
in a second terminal in this directory.

```sh
export GRAIL_ENV=development GRAIL_SQLITE_PATH=/path/to/campfire.sqlite3
go run ./cmd/demo post -room 1 -count 20 -interval 250ms
```

Only use the demo database with local services. Live posts run normal
delivery code, including any integrations you configure.

## Back up and restore a running installation

From the Campfire directory, use the server's `GRAIL_SQLITE_PATH` and
a private backup directory. Give each copy a fresh name.

```sh
mkdir -m 700 -p backups
bin/grail db:backup "backups/campfire-$(date -u +%Y%m%dT%H%M%SZ).sqlite3"
```

Writers can continue while the copy runs. Allow space for the database
and WAL growth during the read. The command publishes a complete file
with a hard link. If the name or a matching `-wal`, `-shm` or `-journal`
file already exists, choose a fresh name. Those files can contain
committed data from a different database. Protect copies like the live
database. They contain sessions, uploads, pending
imports and queued deliveries. Store deployment secrets separately.

To restore, stop every server and worker. Copy the backup to a new
private location with no old WAL or journal files. Keep the backup
itself untouched. Point `GRAIL_SQLITE_PATH` at the working copy and run
`go run ./cmd/worker check` with the matching application version and
deployment settings. Review changes since the backup before resuming
traffic. A restore can reinstate revoked sessions and memberships, and
jobs can repeat mail, push or webhook deliveries already sent. Reconcile
access and pending work before restarting both processes. A queued email
retains its Message-ID across a restore when the sender domain stays the
same. Compare it with your provider’s delivery records. SMTP can deliver
the same ID twice. The local file outbox replaces the matching file.

## Where to put a change

[Accounts](accounts) owns identities, sessions, credentials and registered
devices. [Chat](chat) owns rooms, membership and messages. Assign each
table or view to a records package or to `sql_only` in [grail.json](grail.json).
The latter lets checked queries use the database object without generating a Go relation.
SQLite enforces foreign
keys between packages. For example, [room access](chat/rooms.go) joins
memberships to active users in one query. Banning a user preserves the
membership and immediately denies access.

The [profile controller](web/controllers/users/profiles_controller.go) combines private details from
[Accounts](accounts/profile.go) with memberships from [Chat](chat/shared_rooms.go).
Chat only needs the viewer's ID. The [query count test](web/session_queries_test.go)
checks that the page uses four reads for the session, profile, memberships
and sign-in link.

Follow the transaction when a change affects both packages.
[Registration](accounts/setup.go) grants open rooms before issuing a
session. [Banning](accounts/moderation.go) revokes sessions and enqueues
message cleanup with a cutoff. [Chat](chat/moderation.go) deletes only
messages through that cutoff and broadcasts the removals.

Accounts owns the [shared_rooms view](db/migrate/20261218093000_shared_rooms.sql).
It exposes room IDs and names for open and closed rooms. The bot directory
joins it to each bot’s memberships. Deactivation uses the same view to
remove shared memberships while preserving direct conversations.

Room grants, direct conversation lookup, the room access panel and
the mention picker share the chat-owned
[chat_directory view](db/migrate/20261218110000_mention_titles.sql).
It lists active account IDs, names, avatar versions and bios. Only the
rendered mention link uses the bio for its tooltip. Chat joins its
own memberships when a picker needs a room scope. Accounts signs avatar
links and serves the images. Neither picker reads photos or credentials.

Rooms, permalinks and search read the
[message_cards view](db/migrate/20261223123000_message_cards.sql). It has one
row per message with its author and file, so a new media column is added in one
place. The view checks no access. Every query joins memberships and the active
viewer itself. Search does so before it reads the view, which keeps matches in
hidden rooms cheap. The queries read `m.*` by position. Give a changed view a new
name so the running release keeps working during a deployment.

For notifications, [posting](chat/messages.go) queues work in the same
transaction as the message. [Recipient selection](chat/notifications.go)
depends on room membership, mentions and presence. Chat owns the
[room_presences view](db/migrate/20261217195000_room_presences.sql).
It joins visits to the same user’s session and exposes only room and user
IDs and the two deadlines. Unread badges check presence at posting time.
Room posts and test notifications both read Chat’s
[active_push_devices view](db/migrate/20261218104500_active_push_devices.sql).
Banning someone suspends delivery and keeps their registrations for
when they return. The view leaves browser details in Accounts.
The worker checks membership, presence and mention names before each
group of up to ten concurrent deliveries. Removing a member takes
effect for the next group. It cannot recall messages already handed
to the current group. [Device expiry](accounts/push.go) checks whether
the device registered again during delivery. An HTTP 410 removes only
the registration that was sent. A 404 or 429 leaves it in place.
Each failed device produces its own `campfire.push` report. The worker
continues sending to the other devices. Interrupting the worker during
delivery can still cause a retry of the whole job.

## Import Slack or Discord history

With the worker running, sign in as an administrator and
open **Account settings → Import from Slack or Discord**. Choose a Slack
workspace ZIP, a DiscordChatExporter JSON file or a ZIP of Discord channels.
Include the downloaded assets folders to keep local attachments.

The browser streams the archive after authorization. This upload has no
application size cap. Allow space for a temporary copy, the SQLite archive,
its write log and the imported history. Without JavaScript the regular
multipart form limit applies. Individual attachments follow
`MAX_ATTACHMENT_SIZE`. Imported profile photos use the 1 MiB profile limit.
Each JSON file can have up to 16 MiB. The import refuses the whole archive if
one is larger, before it saves anything. For Discord, set the exporter's
partition limit to split large channels.

If the server with an attachment is down or busy, the import tries it four
times over about half a minute. Then it leaves a note with the file's name in
its place. After three such files in a row, the next ones get one try each
until one works. If this server runs out of disk space, the import stops and
keeps the archive, so you can try again.

Opening another import while one is running returns to its progress page.
If two uploads overlap, the first to commit wins. Both tabs show that
import. The server checks administrator access again before saving.
If the worker stops mid-import, the same queue job can resume as soon as
its lease expires or is released. It skips committed messages. A separate
job cannot take over a live import. Use **Try again** after a failure or
ten minutes without progress. Other connected tabs showing the stopped
import follow the retry automatically.

Successful imports remove the archive and open the first room you can
access. If you have no rooms, you return to the welcome page.
Failed imports keep the archive in the database for retry, including when
you choose another file. If a stored chunk goes missing, the worker stops
and marks the import as crashed. Restore the chunk before retrying.

Slack private channels include active members. Direct conversations keep
their original participants, including former members. This keeps separate
conversations distinct even if only one participant is still active.
Deactivated accounts cannot open the room.

Discord channels become closed rooms for the importer and authors.
Someone who posted only a sticker still joins the room. Campfire skips
the sticker without creating a blank message.
Public threads join their parent room if it has already been imported.
Private threads and threads without a known parent get separate rooms.
A mention can create an account but grants no access to a closed room.
New accounts join open rooms.

Discord exports omit email addresses. Slack users with a matching address
keep their account. For someone without an address, open their profile
from **All people** as an administrator and share the auto-login link
privately. They can edit their name, avatar and bio. Email and password
changes require the current password. Password resets need an address.
New passwords must contain a non-whitespace character and fit within
72 UTF-8 bytes. A password change revokes all sessions and push
subscriptions for that account. The changing browser gets a new session.

## Change the account stylesheet

As an administrator, open **Account settings → Custom CSS**. Save with
the button, Control+Enter or Command+Enter. Save an empty editor to
remove the stylesheet. Pages pick up changes on their next load.

The stylesheet is public and applies to sign-in pages too. Only grant
administration to people you trust with everyone’s interface. CSS can
hide controls or load remote resources. Keep secrets out of this file.

## Post from a bot

As an administrator, open **Account settings → Chat bots** and add a
bot. It joins open rooms automatically. Copy a command for the destination
room. The text command sends the raw body. For files, replace
`/path/to/file` with a local path. A successful post returns 201 and
the message URL in `Location`.

To read a room, send a GET to `/rooms/1/bot/messages` with the same bearer
header. The response lists up to 40 messages in chronological order.
Follow the next link in `Link` for older posts, or start with `?after=42`
to read forward from message 42. Send the header on each request.
Keep credentials out of the query string. The browser message index
rejects `bot_key` before building a sign-in redirect.
`X-Total-Count` counts the entire room at the time of that page.
Pages use creation time, then ID to break ties. Follow the supplied
cursor even when imported messages have higher IDs than newer posts.
If the cursor message disappears, the next request returns 404.
Restart from the latest page if the room is still accessible.

To edit a bot’s own post, PATCH `/rooms/1/bot/messages/42` with raw UTF-8
text or a multipart `attachment`. Sending text keeps the file. Replacing
the file keeps the caption. The response contains the updated post.
DELETE the same URL to remove it. Both changes appear in open rooms.

Bot uploads share two processing slots with browser uploads and imports.
On 503, wait for the delay in `Retry-After` before trying again. The
server checks `MAX_ATTACHMENT_SIZE` on both creation and replacement.
A 422 size rejection leaves the existing file and caption unchanged.

To boost a message, POST up to 16 characters to
`/rooms/1/bot/messages/42/boosts`. The JSON response includes the boost
ID. Append that ID to the same URL and send DELETE to remove the boost.
A bot can only remove boosts it created. The server checks message access
before reading the boost. A missing or inaccessible message returns 404.
Unlike the Rails API, this endpoint enforces the browser’s 16-character
limit and returns 422 for longer boosts.

Prefer the bearer header because URLs can appear in access logs. Treat
both forms of the command as credentials. Generating a new key invalidates
the old one, including for uploads still in progress.

### Receive messages through a webhook

Set the bot’s **Webhook URL** to a trusted endpoint. Give the worker
the same `MAX_ATTACHMENT_SIZE` as the server. In a shared room, select the bot from the editor’s mention
menu. In a direct room, every active bot with a webhook receives the post
except its sender. Automatic replies never trigger another webhook.

The worker POSTs JSON with `user`, `room` and `message` objects.
`room.name` is a string for shared rooms and `null` for direct conversations.
`message.body.plain` omits the recipient’s signed mention and
`message.body.html` contains the display markup. Use `message.path` for
a permalink. **Treat the payload as a secret.** The Once-compatible
`room.path` includes the bot key. Use HTTPS and keep request bodies out
of logs. Administrators can target internal services. The worker does
not follow redirects.

Return 200 with UTF-8 plain text or HTML (up to 64 KiB) to post a reply,
or another media type such as `image/jpeg` to attach a file. Campfire
uses [Once’s media type names](chat/webhook_types.gen.go) for filenames
such as `attachment.jpeg`. Other valid types get `attachment.bin`. For
a later reply, send an empty acknowledgement and POST to `room.api_path`
with the bearer header. Non-200 responses and empty bodies post nothing.
An HTTP 200 body containing only ASCII whitespace also counts as an
acknowledgement, even above the text or file limit. For a nonblank reply,
leading whitespace counts toward the limit. Files retain those bytes.
Missing or malformed types produce no attachment,
but the worker still reports an oversized nonblank reply.
The worker gives the entire exchange seven seconds. A timeout, broken
connection or oversized reply produces a failure message in the room.
For connection failures, look for `source=campfire.webhook` in the worker
log. The `webhook_failure` field distinguishes timeouts, DNS failures,
refused connections, certificate errors, early EOF and other failures
without recording the endpoint.

A delivery can reach your endpoint more than once if the worker exits
before committing the reply. Deduplicate by bot and message ID. The
worker commits at most one reply per delivery. Removing a bot’s membership,
rotating its key or changing the endpoint cancels pending deliveries.
Editing the message body, moving or deleting the message, or removing
its attachment also cancels delivery. The worker discards late replies
but cannot retract a request already sent.

### Recover a failed webhook job

Use the worker's `GRAIL_SQLITE_PATH` and inspect the queue from this directory.

```sh
bin/grail jobs:status bots.webhook
bin/grail jobs:failures bots.webhook
```

Connection failures normally produce a room message. Look here for
parked jobs, such as a reply that repeatedly failed to commit. Treat
the error text as private. After fixing the cause, retry the exact ID
you reviewed, for example `bin/grail jobs:retry bots.webhook failure-42-1`.
The command prints the number changed. Zero means that failure is no
longer parked in this queue. If a writer holds the lock past the
five-second wait, inspect the queue again before retrying.

## Follow a request

Start in [routes.go](web/routes.go) for request handling and
[application.go](web/application.go) for startup. Browser routes take precedence over the
[bot API](web/controllers/bots/routes.go), which checks bot credentials.
Direct reads skip browser form protection. A request for an
[avatar](web/controllers/users/avatars_controller.go) still goes through
the session filter. The browser must revalidate the image before reuse.
After sign-out, even a request with a matching ETag redirects to sign-in.

Each controller binds its public actions explicitly. [FirstRunsController](web/controllers/authentication/first_runs_controller.go) prevents repeat setup.
[UsersController](web/controllers/authentication/users_controller.go) requires a guest and a valid invitation. Both use
the same [registration form and permitted fields](web/controllers/authentication/registration_controller.go).
[ApplicationController](web/controllers/application_controller.go) handles sign-in,
session changes and one-use alerts. The [user routes](web/controllers/users/routes.go)
mount profiles, avatars, the sidebar and push subscriptions. Look under
[web/views/users](web/views/users/) for their templates. The sidebar renders
a fragment and the devices page uses the application layout. Run
`go test ./web/controllers/users` here to exercise these routes independently.

For the timeline, follow `room` and `message` in [the browser routes](web/routes.go).
For example, `GET /rooms/{room}/messages/{id}/attachment` takes both
parameters from its parents and runs
[AttachmentsController.Show](web/controllers/messages/attachments_controller.go).
[Room forms](web/controllers/rooms/routes.go) match after nested resources
and message anchors. The timeline and individual messages use the [message card](web/helpers/message_helpers.go).
Run `go test ./web/controllers/rooms ./web/controllers/messages` here to
check the timeline and template reloads. Run `go test ./web -run RoomPrecedence`
to check overlapping URLs.

For password recovery, start with [authentication.Register](web/controllers/authentication/routes.go).
It mounts [PasswordResetsController](web/controllers/authentication/password_resets_controller.go)
only when mail links are enabled. Run `go test ./web/controllers/authentication`
to exercise sign-in and recovery with the real forms and filters.

For settings and member administration, follow the [account routes](web/controllers/account/routes.go)
to the [controllers](web/controllers/account/) and [views](web/views/account/).
Run `go test ./web/controllers/account` to check invitation rotation without
starting the chat or realtime servers. The [bot editor](web/controllers/account/bots_controller.go)
uses the administrator’s browser session.

The [autocomplete routes](web/controllers/autocomplete/routes.go) serve
editor fragments and the JSON user picker. Run
`go test ./web/controllers/autocomplete` to check format negotiation.

For the bot API, follow [bots.Register](web/controllers/bots/routes.go)
to [MessagesController](web/controllers/bots/messages_controller.go) or
[BoostsController](web/controllers/bots/boosts_controller.go). Both embed
[AccessController](web/controllers/bots/access_controller.go), which checks
bot credentials independently of browser sessions. Run
`go test ./web/controllers/bots` from this directory to exercise the API
without starting the browser application.

Controller responses include the badge version in `X-Version` and
`GIT_REVISION` in `X-Rev` when configured. Protected pages redirect
guests to sign-in before the [browser check](web/controllers/application_controller.go). Campfire
shows upgrade guidance below Safari 17.2, Chrome 120, Firefox 121 or
Opera 104, and for Internet Explorer. Unknown clients can still sign in.

[InvitedController](web/controllers/authentication/invited_controller.go) shares the guest and invitation checks between
signup and verification. The worker checks the cable
log every minute and removes events older than 24 hours in pages of 500.
That includes typing events and message broadcasts. Room history lives
separately. When the worker is stopped, the log keeps growing.
Removing members or deleting a room revokes access and asks former
members’ sockets to reconnect in the same transaction. The worker
removes messages one at a time. With mail configured it also delivers
password resets and invitations.

Edit your [profile](web/controllers/users/profiles_controller.go) at `/users/me/profile`. Changing
email or password requires the current password. A password change
replaces all sessions and signals connected clients after commit.
Choose a photo up to 1 MiB to update your avatar immediately. Uploading
or removing a photo keeps unsaved edits in the form. Save the profile
separately to apply them.

Use the bells on your profile to change notifications without saving
or losing other profile edits. Shared rooms cycle through mentions,
all messages, off and hidden. A hidden room stays on this list so you
can restore it to the sidebar. Direct conversations switch between
all messages and off.

The room menu shows a first name for a one-to-one ping and your own
portrait for a self ping. Group pings show up to four portraits and
everyone else's initials. Open the ping to see the full names.

Scroll the row sideways to see suggestions. Choose an avatar to start
a ping. People already in a direct conversation with you, including
group conversations, drop out of the suggestions. To find anyone or
start a group, choose **Ping** at the start of the row and type part
of a name. Use the arrow keys and Enter or Tab to add someone.
Backspace in an empty field removes the last person.
A room list update keeps your choices and the
text you’re typing. Escape dismisses suggestions, then cancels the picker.
Choose **Start Ping** to open the conversation. If someone has lost
access since you picked them, review the remaining names before
submitting again. You can still open the original conversation from
the sidebar.
**Choose from all people** works without JavaScript. Closed rooms with
more than 20 people show a filter that keeps checked names selected.

Under **Appearance**, choose **Always light**, **Always dark** or
**Same as device**. The preference stays in this browser. Other tabs
pick it up when you return to them.

Sign-in records the user agent and public client IP. Authenticated HTTP
requests refresh them once the last activity is more than an hour old.
A private address clears the stored IP. Socket checks leave activity
unchanged. Sessions expire 24 hours after sign-in regardless of activity.

Under **Edit profile**, copy the sign-in link or scan its QR code
to open your account on another device. Administrators can recover
access for an active member from that person's page. Share a recovery
link only with its intended recipient. Opening it signs that browser
in as the linked user, replacing its previous session. The link works
for four hours and stops working after a password change.

If Campfire asks you to sign in while opening a page, a password reset
or sign-in link opened in that browser can take you back to the page.
Campfire remembers the most recent destination in an encrypted cookie
for 15 minutes and clears it on sign-in or sign-out. The link itself
contains no destination. On another device it opens your home page.

Treat these links and their QR codes as credentials. Use HTTPS and
exclude `/session/transfers/`, `/join/` and `/qr_code/` paths from access
logs and analytics. QR URLs encode the entire link. Grail's request
reporter records the matched route pattern. Configure proxies separately.

Keep SQL in the domain. [Rooms](web/controllers/rooms/rooms_controller.go) passes the signed-in user
to [membership-scoped lookups](chat/rooms.go). The
[connection](web/channels/connection.go) checks the session and the [room channel](web/channels/room_messages_channel.go)
checks access at subscription and before each delivery. Find a handler by
its subscription name. For example, `PresenceChannel` lives in
[`presence_channel.go`](web/channels/presence_channel.go). Run
`go test ./web/channels` to check room access on reconnect without the router.

## Coverage

Compare the upstream first-run controller and model tests with
[TestFirstRun](web/first_run_test.go) and [the setup race](accounts/setup_test.go).
SQLite reserves the singleton account and inserts the user, optional
avatar, room, membership and session in one transaction. A failure at the
session insert leaves setup open. An encrypted, process-local flash cookie
carries errors across redirects. The avatar limit is 1 MiB and the stored
preview is WebP, fitted within 512×512 pixels. The first-run screen uses the upstream styles and icons
([license](MIT-LICENSE)). Chat and administration are in progress.

## Recover a password locally

### From the server console

An operator with database access can recover an active member’s account
without mail or the previous password. From this directory, use the same
`GRAIL_SQLITE_PATH` as the server. Supply one UTF-8 line of at most 72
bytes from a private file or password manager.

```sh
go run ./cmd/reset-password ada@example.org < /private/path/new-password
```

Keep the password out of command arguments and shell history. The
[command](cmd/reset-password/main.go) prints `Password has been reset` on
success. It signs out every device, removes push subscriptions and asks
open sockets to disconnect. The member must sign in again. A concurrent
password or email change cancels the reset.

### Through email

To inspect the reset, email verification and existing account messages,
run `go run ./cmd/mailers` here and open the printed loopback URL. Choose
HTML, Plain text or Headers. Edit a template in `accounts/account_mailer`
or its layout and refresh. The command uses [sample data](accounts/account_mailer.go)
and the delivery templates. It needs no database, keys or mail service.
The links are placeholders. Run the command from this directory so it
can read `web/assets/app-icon-192.png` for the inline logo.

Set the same random 32-byte hex `RESET_KEY` for the server and worker.
Leave the key unset or set `SMTP_ENABLED=false` on both to disable
account mail. Configure the worker with `MAILER_FROM_ADDRESS` (for example,
`Campfire <team@example.org>`) and `BASE_URL` (for example,
`https://chat.example.org:8443`). Without an explicit origin the first
host in `TLS_DOMAIN` supplies the public HTTPS address. The sender’s
domain must be ASCII because it also supplies the Message-ID domain.

Choose one [delivery destination](../../mailer/README.md#smtp-submission).
Set `RESET_OUTBOX` to a private directory outside the checkout for local
mail, or set `SMTP_ADDRESS` for a TLS relay. Run `go run ./cmd/worker check`
to validate settings, then restart `bin/grail server --worker ./cmd/worker`
and request a link at `/session/password_resets/new`. For local delivery
open the path from the saved email on the loopback server.

The [account mail worker](accounts/account_mailer.go) handles both reset
and signup requests. All three emails share an [HTML layout](accounts/layouts/mailer.html.grail)
with the current account name and logo. Each includes a plain text version
with the same links.

A crash after SMTP delivery can cause a duplicate.
On [retry](accounts/account_mailer_test.go) the worker keeps the message
ID and checks the current account again. Changing the password or email
address cancels a pending reset. Signup replies stay with the address
that requested them. If that address belongs to an active member by
delivery time, the worker sends sign-in instructions. Otherwise it sends
a join link. Rotating the invitation cancels pending signup mail.

[Recovery](web/passwords_test.go) exercises the queue, link, password
replacement, revocation of prior sessions and immediate sign-in.
The form supplies the verified email to password managers. Only the
reset token determines which account changes, even if someone edits
that email in the browser. The
[configuration test](cmd/worker/main_test.go) opens the same schema
through the worker boot path. Rate limits and flash keys are local to
one server process.

## Manage rooms

Start in All Talk. Press Tab and then Enter on **Skip to main content**
to move past the room list to the messages.

If a room is deleted or you lose access, a saved room link or message
permalink takes you home with a one-time alert. Campfire opens your last
visited room if you still have access. Otherwise it opens your first
available room or the welcome page if none remain.

If you have no rooms, open the room menu to start a
ping or join a room when it appears. Choose **New Chat Room** to invite every active user,
including future signups. Choose **Give only some access to this room**
to limit membership to the checked people. The creator and administrators who belong to a shared
room can change its name or switch its type. Opening a closed room makes
its history available to everyone. The administrator can restrict shared
room creation under **Invite people**. Members can still start direct
conversations and open **Settings for this room** (•••) to see people
in a shared room.

When you start a ping or type an @mention, people search ignores case
across scripts. For example, `strasse` matches `Straße`. Use `_` for one
character or `%` for any number of characters. Emoji search treats both
characters literally.

Switch between everyone and selected people while naming a room. With
JavaScript enabled, the name stays in place. For accounts with more than
20 active users, **Filter people** narrows the list without changing
selections. A closed room needs at least one active member. If someone
you selected loses account access before you save, review the updated
list and submit again. The room keeps its previous name and membership
until the edit succeeds.

Choose **New Ping** to talk to a fixed set of people.
Press Enter to add the highlighted person. While a name is still in the
search field, Enter cannot start the Ping. Clear the field and press Enter
to start the Ping with the selected people.
Selecting the same people again opens the same conversation. A direct
conversation cannot become an open or closed room. Choose **Settings for this Ping**
to delete it for everyone. Any participant can do this. Only the creator
or an administrator who belongs to a shared room can delete it from its
edit page. [Deletion](chat/destroy_room.go) closes an open room before
removing memberships so new signups cannot join while cleanup is pending.
The worker deletes one message at a time. If an import restores membership
before cleanup finishes, the worker leaves the room and its remaining
messages in place. It cannot recover messages already deleted.

Use the bell to cycle between mentions, all messages, off and hidden.
Hiding a room removes the sidebar link on your other devices. You can
still open the room by URL and use the bell to restore the link. Direct
conversations switch between all messages and off. Changing the bell in
your profile or a room updates the same bell in other tabs signed into
that browser session.

In development, open **Edit profile** and choose **Push Notifications Dev Mode**
to see the browser and endpoint for each device, send a test notification
or remove a subscription. In other environments, signed-in users can open
`/users/me/push_subscriptions` directly. The back arrow returns to your last
accessible room. A browser with an existing subscription
and notification permission can register again after a password change.
Signing out removes that browser’s endpoint. Changing the password removes
every device.

To install Campfire, open **Edit profile** for browser-specific help or
use your browser’s install menu. On iPhone and iPad, choose **Share** and
**Add to Home Screen** in Safari, then open Campfire from the home screen
to enable notifications. The installed app uses your account name and logo.

To add push to an existing deployment without changing the web secret,
run `go run ./cmd/generate-secrets --push-only "$HOME/campfire-push.env"`.
Keep an existing pair when moving from Once so subscriptions stay valid.
Run `go run ./cmd/worker check` to verify the pair. On localhost or
HTTPS, click the bell to grant notification permission and subscribe.
The bell pulses until the first click. The browser and installed app
remember that click separately.
Without a key, the bell changes the saved preference directly. The
service worker handles incoming notifications and room links. Set the same
`VAPID_PUBLIC_KEY` in the worker with its matching base64url
`VAPID_PRIVATE_KEY` and an operator contact URI in `VAPID_CONTACT`
(for example `mailto:ops@example.org`). Run the worker and use **Send
test notification** on your subscription. The worker sends room previews
to offline members according to their notification settings. It removes
expired subscriptions and reports failed deliveries. A provider failure
on one device does not retry the entire room.
If shutdown interrupts a delivery after the worker's grace period,
the next worker reads the current recipients and starts the job again.
Devices that already received the notification may receive it twice.

The sidebar lists direct conversations by recent activity, followed by
shared rooms sorted by name in your browser’s locale. Adding or removing a
boost moves a direct conversation up the list on the next sidebar refresh
without changing its unread status. A dot marks each
unread room. On a phone the closed room menu also shows a dot.
Browsers that support app
badges can show the number of unread rooms on the app icon. Opening a
room dismisses its notifications on this device even while Cable connects.
Notifications for messages posted after the page snapshot stay visible.
Once connected, the room sends a read event to your other devices.

After five seconds in the background a tab stops
marking that room as read. A second visible tab keeps the room active.

[Room forms](web/controllers/rooms/room_forms_controller.go) take their room type from the route.
[RoomForEdit](chat/room_settings.go) reads the room, permissions and
participant list from one snapshot. [Chat](chat/shared_rooms.go)
checks access again, changes membership
and signals affected users in one SQLite write transaction. The browser
fetches its own authorized room list on subscription and on each signal.
Room data stays out of notifications.

## Try live chat

From All Talk, choose **Invite people** and copy the link into a private
browser window. Sign up with a second address. Send a message as the
administrator and watch it appear in the other window. Members join open
rooms only. Members can copy, scan or share the same invitation.
**Regenerate join link** lets administrators invalidate the previous
link immediately, including open signup forms. Anyone with the current
link can register. With the local mail worker configured, an administrator can enable
**Verify email addresses on signup**. Open the link in the captured
email within one day. The link fixes the email address and invitation
code. You can correct a rejected signup without requesting another link.
Reopening a used link in another browser still requires sign-in. Existing
members receive a sign-in link with their email filled in and a link to
request a password reset. [All three account emails](testdata/mailer-cases.txt)
use paired [HTML and plain text templates](accounts/account_mailer).
Rotating the code invalidates outstanding signup links. The worker skips
queued mail for the retired code. As in Once, verification is off
when mail is disabled. Keep RESET_KEY configured on every web process
when relying on this setting.

Open **Custom emoji** from account settings to add or remove images.
Names accept up to 14 letters, digits, underscores, plus signs or hyphens.
The server strips colons and lowercases the name. PNG and JPEG previews
fit within 128 pixels. GIF and WebP keep their original bytes and animation.
WebP accepts up to 512 frames totaling 16 million pixels. Uploads are
limited to 128 KiB. Administrators can restrict new
uploads and remove anyone’s emoji. Other members can remove their own.
In a room, type `:` and part of a name, then press Tab to insert the
first match. Names beginning with your search come first. A deleted
emoji appears as ☒ in saved messages, even if someone reuses its name.
A literal shortcode such as `:wave:` follows the current image for that
name. Inside code blocks and inline code it stays text.

Open **Message options** (•••) in a room to react, copy a link or
reply to text. Authors and administrators can edit from the same menu.
For files, the menu offers a download and, on supported devices, sharing.

Choose **New boost** (+) for up to 16 Unicode code points. Start with a
non-space character. Each 🔥 counts as one. Some emoji combine several
code points. A custom emoji counts as its full name including both colons.
If someone has already reacted, choose **Add a boost** beside the reactions in the room or in
search results. Type `:` to find an emoji. Up and Down stop at the
first and last suggestions. Enter or Tab inserts the selection.
Escape closes the list. Press Escape again to cancel the boost. Only the
person who sent a boost can delete it. Select your reaction or press
Enter to reveal its delete button. Select the portrait to visit the
author’s profile. Signed avatar links require sign-in on the first
fetch. Shared caches can reuse the image for 30 minutes and serve it
stale for a week while revalidating. A new upload changes the URL in
freshly rendered messages.

Administrators can rename the account and change its public logo on
`/account/edit`. Choosing a logo uploads it immediately. Save the name
separately. Names appear in email subjects
and must fit on one line within 200 UTF-8 bytes. Upload one image up to
1 MiB. SQLite stores only the two PNG previews, fitted within 512 and 192
pixels. An invalid replacement preserves the old logo. Deleting a logo
restores the stock icons from Once ([license](MIT-LICENSE)). The public
`/account/logo` and `/account/logo?size=small` URLs can remain cached.
The browser tab icon, Apple touch icon, settings screen and room header
use the same logo version on each page load. Room headers show the small
preview only when the account has its own logo.

Each switch saves just that setting. **Voice notes** starts on. Turning it
off hides the recorder the next time someone opens a room. People can
still play existing recordings and attach audio files. Email verification
appears only when mail delivery is configured.

Administrators can change roles or remove members from account settings.
Removal ends sessions, releases the email address for a new signup and
removes shared room memberships. Campfire disconnects the member’s room
tabs. If a pending text message reaches the server after removal, the
sender sees the sign-in page and the message stays unpublished.
Direct conversations and past messages survive. Select a former member’s
avatar on a message to see their name, portrait and departure notice.
Their profile no longer offers a direct conversation or a sign-in link.
The account must retain an active administrator.

Open **People** in the room menu to find a member. Select their name
to see their profile and start or reopen a direct conversation. The
pencil beside your own name opens your settings. Administrators can
ban another member from their profile. A ban ends their sessions and
blocks writes from public addresses recorded on those sessions. For an
IPv6 address that is its whole /64 network. This also affects other
people sharing a public address, but not the network that the
administrator bans from. If a ban does cover an administrator, they can
still lift it while signed in. Configure trusted
proxies before deploying behind a reverse proxy. Sessions that predate
address tracking have no recorded address. Bans preserve device
subscriptions for a later unban. Deactivation removes them. Only
administrators can open a banned member’s profile to lift the ban.

Run the worker to remove messages and broadcast the removals. Until then
the messages remain visible. **Remove ban** allows a fresh sign-in.
Cleanup still removes earlier posts and preserves posts made after
the ban was lifted.

The other browser receives the sanitized article over Action Cable.
While you type, other members see your name above the composer.
Sending or clearing the draft removes it. If you close the tab, the
indicator disappears after five seconds. Typing events carry the
author’s ID and name. Draft text stays in the browser.

Send `/play bell` as a message to play a sound in the room. Choose a
name from the [Once sound catalog](web/helpers/sounds.go) ([license](MIT-LICENSE)).
Click the speaker to play it again or if the browser blocked playback.
Opening history and editing a message stay silent. Unknown commands
appear as ordinary text.

Choose **Edit message** on your post to edit in place. When caught up
with an empty composer, press Arrow Up to edit your last visible post.
This works from the composer or the page itself. Other controls and
modified arrow keys keep their usual behavior.
Opening the edit link in a new tab gives you the same rich text controls.
Press Escape to close an open suggestion list, or to discard the draft
when the list is closed. Press Control/Command + Enter to save.
For an attachment, the editor shows the file with controls to
close the editor or delete the message. A multipart PATCH can replace
the file and change the caption independently. Administrators can
also edit and delete another member’s post. Campfire checks edit access
before processing a replacement file and again inside the transaction.
Losing access during an upload prevents the edit and its broadcast.
**View message** works without JavaScript. Choose **Back to room** to
return to that message in context, even if newer posts have arrived.

If an imported post has text that Campfire cannot parse, readers see
**Message unavailable**. The author or an administrator can choose
**Edit message** to replace the text or delete the post. The editor starts
empty. Viewing the post leaves the original content intact.

Paste a public link to request a preview. Campfire sends the URL to
the destination and checks the optional image. It asks fxtwitter.com
for Twitter and X posts. Readers load the image directly. A slow or
missing preview leaves the link usable. A signed snapshot keeps the
title and description stable across edits. Replies quote the link
without copying the card.

Use **Attach files**, drop files on the message history or composer,
or paste them into the composer. Preview images and play voice notes
locally before sending.
Select a filename to remove that file. Each file becomes a separate
message when you send. Campfire uploads the files in the order shown,
one at a time. You can keep sending text while they upload. A failed
upload leaves the other files in the queue. Pick the file again to retry.
The browser saves text drafts only.

An author or administrator can also send a multipart PATCH to
`/rooms/1/messages/42` with `message[attachment]` to replace the file.
Omit `message[body]` to keep the caption or supply a new caption to change
both together. An empty string, whitespace or an empty editor paragraph
clears the caption. The timeline shows
the file alone. Search still uses the stored caption, falling back to
the filename when the caption is empty.

To remove the file, send a URL-encoded PATCH with `message[attachment]=`.
The existing caption becomes the visible message unless you also send
`message[body]`. Removing the file would leave an empty message if neither
contains text, so Campfire returns 422 and keeps the file. Leaving a
multipart file picker unselected always keeps the existing file.

Set `MAX_ATTACHMENT_SIZE=25MB` before startup to change the 1 MiB
default. Units use powers of 1024. Fractions such as `1.5 GB` round
down to whole bytes. Invalid settings stop startup. An explicit `0`
removes the application size limit. Budget proxy limits, temporary
disk, SQLite writer time and browser memory before raising it. The
browser checks the limit before uploading. If the server limit changes
while a tab is open, a file over the new limit gets a 422 response with
the current limit. Requests too large to parse get 413. A message can
include both a full-size file and a 64 KiB caption.

The browser upload timeout is 60 seconds. Voice recording and sharing
hold the file in browser memory.

Download, share, preview and playback links identify the file shown in
the message. Replacing it invalidates those links. Reload the room to
see the replacement. Quotes continue to show “[file unavailable]”.

SQLite stores originals in 1 MiB parts. Before loading each part of an
original or playback file, Campfire checks that the file and room membership
still match the ones that started the download. A part already loaded can
finish sending. Leaving and rejoining requires a new request.

For inputs up to 8 MiB, the server previews JPEG, GIF, PNG and WebP.
The [media worker](../../storage/media/README.md) handles TIFF, AVIF
and HEIC after posting. Install FFmpeg with these decoders on the worker
and wherever you run preview repair. Larger images and failed conversions
remain downloadable. If the browser cannot display the original image,
the viewer shows the PNG preview. Download and Share use the original.
The [upload checks](testdata/middleware-cases.txt)
cover the distinction between originals, which always download as binary
attachments, and generated previews and playback, which carry media types.
Requests for multiple ranges receive HTTP 416.

After a restore or a decoder upgrade, run `go run ./cmd/repair-previews`
with the server's `GRAIL_SQLITE_PATH` to rebuild missing message image
thumbnails from originals up to 8 MiB. The command also measures older
thumbnails and video posters so the browser can reserve space before
they load. It reads the existing preview without reopening the original.
Each repair commits separately. Rerun after interruption. The skip count
includes unreadable files and files changed during repair. Reload the room
to see the results. The media worker creates new video posters.

Campfire validates avatars, account logos and custom emoji before storing
their display images. If one is lost, upload it again. A failed validation
leaves the existing picture in place.

Click a preview to open the original in the image viewer. Use Download
file to save it or Escape to close. Other files download directly.
In the installed iOS app, use Share to save files. Download stays
available for files the browser cannot share. If the download
takes too long for the browser to open the share sheet, tap again while
the viewer is open to share the downloaded copy. Each download
checks current room membership. Deleting the message removes its
original and preview. Files already embedded in rich text show their
name and size, including inside blockquotes. The editor shows the name.
On the next render a rename updates the label, while deleting or
replacing the original shows `[file unavailable]`. A quote cannot
carry a file into another room.

On HTTPS or localhost, choose **Record a voice note** and allow
microphone access. Stop to listen before sending or remove the draft.
Send during recording to post the clip and any text as separate
messages. If the room goes offline, Campfire stops recording and keeps
the clip in the composer. If you were still waiting for microphone
permission, tap **Record a voice note** again after reconnecting.
Leaving the room discards an unfinished recording. Voice notes use
the same file limit as uploads. The browser uses
[fix-webm-duration 1.0.6](FIX-WEBM-DURATION-LICENSE) for WebM recordings.

Install FFmpeg with libx264 and ffprobe on the worker PATH. The
[media worker](../../storage/media/README.md) prepares a poster and,
when needed, an MP4 while the main worker continues handling messages
and mail. The player updates in the room when the job finishes.
A failed poster leaves the MP4 usable. If conversion fails, the player
shows any completed poster and uses the original video.
If the current upload has a missing chunk, the worker reports an
unexpected end of file. Restore the original data before retrying.
Deleting or replacing the upload safely ends work on the old file.
Videos above 256 MiB or with unsupported codecs keep their original
download and depend on browser playback support.
The same worker measures audio duration. On the next page load, the
player can show it without fetching the file. Until then, visible
players request metadata from the original. Use
Download to save the original even if the browser cannot play it.
The app identifies files during upload and uses the browser's declared
type to distinguish audio and video in shared containers. This hint
only affects presentation. All original files keep binary download headers.

The room uses [Lexxy 1.0.4](LEXXY-LICENSE) for composing and editing.
On desktop, Enter sends and Shift + Enter adds a line. Choose **Formatting**
to open the toolbar below the draft. Enter then adds a line and
Control/Command + Enter sends. On narrow screens, focusing the draft
hides Search and the speech bubble to make room for typing.
On touch screens, tap **Send**. Choose **Reply** to quote a text message
with its author and permalink. Following the citation opens the original
in the current tab. External message links open a new tab. Quoting a
custom emoji copies the shortcode. It follows the current image for that name and stays readable
if the emoji is removed. The editor asks before replacing an
unsent draft. Without the editor, the native form
remains usable.

Rooms highlight plain code blocks using [Highlight.js 11.9.0](HIGHLIGHT-LICENSE)
and the twelve languages bundled with Once. The browser loads the local
script on demand. If it fails to load, the code remains readable.

Type **@** and part of a name, then press Tab to mention a room
member. The menu shows up to 20 active matches. Editing keeps the
reference, while quoting copies just the visible name. Old messages
show **@someone** when the referenced user leaves, becomes inactive
or the mention signature cannot be verified.
A saved draft with an unavailable mention needs editing before sending.

Unsent messages stay in local storage by account and room when available.
They survive sign-out and are readable by people with access to the
browser profile. On desktop, returning to a room places the cursor at
the end of a saved draft. Opening a message link leaves focus on the
page. On touch devices, tap to resume editing.

Inline edits stay in the open page only. Sending immediately opens the
composer for the next message.
Pending posts appear below the timeline. Text messages send in order
and can arrive before files sent with them. The preview
keeps basic formatting even if delivery fails. Links stay inactive and
posts with embedded media use a text preview until the server responds.
Switching rooms in the sidebar lets queued sends finish in the original room.
When you navigate away, this tab saves unconfirmed text in session storage if
available. On return, Campfire checks the messages on screen. It never
resends automatically. Check the room before resending because the post
may have arrived outside the visible history. **Restore draft** recovers
the formatted message and asks before replacing newer work. **Dismiss**
removes the pending copy.

After changing your password in another tab, reload open rooms before
sending. The live connection can recover while the form still has an
expired token. If a send fails, check the room after reloading and
reattach any files you still need to send.

If a send fails while the composer is empty, Campfire can put the text
back for you. If another tab has saved a newer draft, the recovered text
stays in the sending tab. Campfire clears that automatic copy when it sees the
delivered message, even after reopening the room. Editing the text,
choosing **Restore draft** or dismissing the warning keeps the draft.
A rejected file shows its size error beside its name. A delivery
warning stays until all uncertain posts are confirmed or dismissed.

If the room reconnects while a send is in flight, Campfire checks current
history before showing a late confirmation. A post deleted in the meantime
stays deleted.

A client ID only confirms a pending post from the same author. Two
people can submit the same ID. Edits preserve the original client ID
so a reconnect can confirm a post even after its text changes.
Like Rails’ `dom_id`, the room uses the
stored message key for edit targets. The [two-browser test](web/testdata/message-identity.mjs)
checks both copies after a live edit with distinct and reused client IDs.

[Turbo](TURBO-LICENSE) and [Action Cable](ACTIONCABLE-LICENSE) come from
the single `turbo-rails` browser bundle pinned by Campfire at
`41afa4b3e4fb` (Turbo 8.0.23). We omit its source map. Frames handle
message edits. Sidebar room links use Turbo Drive. Each visit fetches
the room again, restores the browser theme and switches subscriptions
on the existing socket. Changing sessions forces a full reload. Other
links outside frames use normal browser navigation.

Times and day boundaries follow your browser’s time zone. Consecutive
posts by one author within five minutes share a heading. Select a
portrait to visit the author’s profile. Select the timestamp to open a
message with up to 40 posts on either side. A missing message opens the
latest page. Scroll in either direction to load more or choose **Jump to
latest**. While there’s a gap, new posts appear in order as you page
forward. Sending from an older page takes you to the latest messages
after the server confirms delivery. An open message or boost draft
keeps its place if it would otherwise fall outside that page. The
browser keeps up to 300 posts.

If the server permits reconnection, the room tries once after one to
two seconds, then leaves retries to Action Cable. After five seconds
offline, the composer pauses until reconnection. Your draft stays in
the editor. When the browser comes online it checks the connection
without waiting for the next retry. A permanent disconnect requires
reopening the page.

Returning to a tab hidden for [more than a minute](testdata/grail_visibility_test.rb)
refreshes both the sidebar and the room, even if the socket stayed open.
Shorter switches leave the current history alone.

When you open a room, [Chat](chat/rooms.go) reads the room title,
your membership and the initial messages in one SQLite snapshot.
After subscribing, the room reloads the permalink window or fetches
40-message pages from the latest post back to the old window. During
reconnect a reader scrolled back in history sends up to 40 post IDs
starting at the first visible post. The room keeps the first surviving
post in place. If all are gone or you open a deleted permalink directly,
the room shows the latest page. Unchanged posts keep their players and playback
position. Message and boost drafts stay attached for posts still
in the authorized window. Missed edits and boosts refresh around the
open draft. Drafts live in the page and are lost on reload. Removing
a post also removes its open editor when the reader reconnects.

In a connected room, Cable updates the boost list in commit order.
The browser asks for `Prefer: return=minimal` on boost writes. A successful
write returns 204 and closes the submitted editor if its text still
matches. Search results, standalone messages and disconnected rooms
follow a redirect to the updated list. Reconnecting refreshes the room
if a change was missed.

For live edits and boosts, [Once](testdata/grail_scroll_test.rb) keeps
the content below the change in place. The [room](web/assets/room.js)
also does this for deletions. It measures the shift after the browser
lays out the change, including any newly visible author heading. The
[browser check](web/testdata/catch-up.mjs) covers 390 and 1280 pixel
viewports and changes below the visible area.

Browser and bot actions bind [message streams](web/streams.go) to the
request's template snapshot. The worker calls `LoadMessageStreams` once
at startup. Webhook replies use `streams.Append`, video preparation uses
`streams.Replace` and moderation uses `streams.Remove`. Each callback
has its own Go type. Passing the removal callback to `Publish` fails
at compile time.

[The delivery test](web/messages_test.go) checks identical HTTP and
retained Turbo Stream payloads, rollback on broadcast failure, and loss
of membership between enqueue and delivery. [Concurrent readers](web/delivery_test.go)
share the rendered payload but each socket checks its own permissions.
An existing subscription receives queued events in publication order,
so an edit can follow an older version. A new subscription starts at
the current topic position and catches up over HTTP. A final socket write can
still race revocation. Stream names are scoped to one server process.
Restarting requires refreshing the page. The [worker](cmd/worker/main.go)
trims broadcast payloads after 24 hours. Topic positions survive trimming.
If a socket disappears without closing its visit, the worker removes
the visit when its session expires. A missed heartbeat stops presence
after a minute, but a sleeping tab can still return on the same session.
Leaving and rejoining a room requires fresh subscriptions for presence,
typing and messages.

## Check touch input

The boost test uses Chromium for the sender. The touch reader and
sharing test use the selected browser. Set `GRAIL_PLAYWRIGHT` to the
Playwright module path and install the browser builds you want to test.
With all three installed, run from Grail’s root

```sh
for engine in chromium firefox webkit; do
  ONCE_MEDIA_BROWSER=$engine GRAIL_BROWSER_CHANNEL=chromium \
    go test -count=1 ./examples/campfire/web \
    -run '^TestBrowserComposer$/^boosts_and_emoji$|^TestBrowsersMessageFiles$/^touch_sharing$' || exit 1
done
```

On a phone, use a slow connection and open **New boost** from the
message menu. Start typing before the form arrives. Keep the keyboard
open and confirm that the next character appears in the same field.
Submit the boost, then repeat with **Add a boost** beside it.

With a Japanese keyboard, start composing `に` before the response and
choose `日` after it arrives. The field should contain just `日`.
Try switching to the composer while the form loads. Continue typing
and send the message. The keyboard should stay visible and the next
keystroke should go into the composer. Browser automation checks focus,
selection and the reduced viewport. Chromium also exercises text
composition. Firefox uses a narrow desktop viewport with touch events.
Only the device check confirms keyboard visibility.

The sharing test taps the join and sign-in links, then holds a picture download
until the browser expires the tap. The second tap must share the original
bytes without downloading again. The test simulates the share sheet.
On a phone, also check that the native sheet opens, cancellation leaves
the viewer usable and a recipient gets the right file.

## Check media playback

With FFmpeg and ffprobe on PATH, set `GRAIL_PLAYWRIGHT` to the installed
Playwright module path. Install its Firefox and WebKit builds and run
from Grail's root on a host with H.264 playback support. The test uses
FFmpeg's libmp3lame encoder to generate a two-second mono MP3.

If Firefox loads the audio duration but playback never starts on macOS,
point `PLAYWRIGHT_BROWSERS_PATH` at the directory where Playwright installed
the browsers. A symbolic link to the `firefox-*` directory can cause this
stall even when it resolves to the same executable.

```sh
for engine in firefox webkit; do
  ONCE_MEDIA_BROWSER=$engine go test -count=1 ./examples/campfire/web \
    -run '^TestBrowser(MessageMedia|VoiceNotes)$' || exit 1
  ONCE_MEDIA_BROWSER=$engine go test -count=1 ./examples/campfire/web \
    -run '^TestBrowsersMessageFiles$/^upload_and_manage$' || exit 1
done
```

The tests use a synthetic microphone and the browser's own recorder.
They play the uploaded audio and the worker's MP4. The default Chromium
run checks WebM playback and MP4 byte ranges. The upload test exercises
paste, drop, the image viewer and share retries with a simulated share sheet.

For a real microphone check, use a private test room on localhost or
[HTTPS](#try-campfire-on-a-phone). Open it in Firefox and Safari.
In each browser, deny access once and check that the composer still
accepts text. Reset the site's microphone permission, record a few
seconds of speech and stop. Check that the microphone indicator clears,
the draft plays and the other browser has received nothing. Send it,
reload the other browser and listen there. Repeat in the other direction.

To check Safari playback of the worker's MP4, send a short WebM video
with visible movement while the media worker is running. Wait for the
poster, then play and seek in Safari. Confirm in the Network tab that
the player fetched the `playable` attachment as `video/mp4`. Playing
the original WebM would miss the conversion step.

## Check container shutdown

From this directory, build the CLI for the Docker host architecture and
run the [boot probe](testdata/boot-init.sh). It checks that PID 1 reaps
an orphan while both services keep running, then both drain on shutdown.

```sh
probe=$(mktemp -d)
GOOS=linux GOARCH="$(go env GOARCH)" CGO_ENABLED=0 go build -o "$probe/grail" ../../cmd/grail
docker run --rm --network none --init -i -v "$probe/grail:/grail:ro" golang:1.27 timeout 90 sh < testdata/boot-init.sh
```

## Repeat the Rails comparison

Use a disposable checkout of the pinned upstream revision, its locked
bundle and a separate test database. Run Grail's probes directly from
the sibling checkout so the upstream inventory excludes them.
From the Once checkout, run these commands
in Bash or zsh. The message line numbers select tests at the pinned revision.

```sh
export RAILS_ENV=test PARALLEL_WORKERS=1
bin/rails db:test:prepare
bundle exec ruby -Itest ../grail/examples/campfire/testdata/inventory.rb > /dev/null
bin/rails test test/bin/boot_test.rb test/script/admin/reset_password_test.rb
bin/rails test test/mailers test/integration/content_security_policy_test.rb test/middleware/uploaded_script_guard_test.rb
bundle exec ruby -Itest ../grail/examples/campfire/testdata/grail_account_mail_test.rb
bin/rails test test/system/composer_test.rb:92:110:135 test/system/{session_reset,push_subscription_resync}_test.rb
for probe in composer settings setup_trace room_routes people directory search search_browser moderation moderation_browser attachment_edit presentation bot_upload sound sound_browser code badge ping visibility notification scroll upload; do
  bundle exec ruby -Itest "../grail/examples/campfire/testdata/grail_${probe}_test.rb" || exit 1
done
bundle exec ruby -Itest ../grail/examples/campfire/testdata/sidebar_test.rb
bin/rails test \
  test/models/{first_run,room}_test.rb test/models/rooms/{direct,direct_concurrency,open}_test.rb \
  test/channels/{room_messages_channel,presence_channel,unread_rooms_channel,application_cable/connection}_test.rb \
  test/controllers/{first_runs,welcome,sessions,sessions/password_resets,users,accounts/join_codes}_controller_test.rb \
  test/controllers/{users/email_verifications,accounts,users/profiles,users/avatars}_controller_test.rb \
  test/controllers/messages_controller_test.rb:12:19:27:35:43:72:224:234:244:254:265:276 \
  test/controllers/{rooms,rooms/opens,rooms/closeds,rooms/directs}_controller_test.rb
bin/rails test test/models/user/transferable_test.rb test/controllers/{sessions/transfers,qr_code}_controller_test.rb
bin/rails test test/controllers/accounts/custom_styles_controller_test.rb test/system/custom_styles_test.rb
bin/rails test test/controllers/messages/boosts_controller_test.rb test/helpers
bin/rails test test/controllers/searches_controller_test.rb test/models/message/searchable_test.rb test/models/message_test.rb:102
bin/rails test test/system/{message_menu,choosing_a_color_scheme}_test.rb
bin/rails test test/system/{presence,unread_rooms,closing_notifications}_test.rb
bin/rails test test/system/{message_id_spoofing,reconnecting,catching_up_after_a_dropped_connection,messages_removed_while_away}_test.rb
bin/rails test test/system/sending_messages_test.rb:68:88
bin/rails test test/system/{sharing_files,uploading_files}_test.rb test/controllers/messages_controller_test.rb:86
bin/rails test test/system/catching_up_test.rb:8 test/system/using_custom_emoji_test.rb:8:23:42
bundle exec ruby -Itest ../grail/examples/campfire/testdata/grail_bell_test.rb
bundle exec ruby -Itest ../grail/examples/campfire/testdata/grail_share_test.rb
bundle exec ruby -Itest ../grail/examples/campfire/testdata/grail_player_test.rb
bundle exec ruby -Itest ../grail/examples/campfire/testdata/message_pages.rb
RICH=1 bundle exec ruby -Itest ../grail/examples/campfire/testdata/message_pages.rb
bundle exec ruby -Itest ../grail/examples/campfire/testdata/mixed_pages.rb
```

To check all eleven maps, configure the [live checks](../../CORRECTNESS.md#running-the-checks)
including `GRAIL_PLAYWRIGHT`. Run this from Grail’s root with the pinned
Once checkout and its test bundle available.

```sh
GRAIL_CAMPFIRE_ROOT=../once-campfire bin/verify rails chromium
```

A test loads the Rails test definitions and checks each case against
the maps. The two parts run the mapped Go tests, and none may skip. Run the Rails tests separately as above. Compare the
assertions to decide whether the behaviors agree.

For a focused comparison, run `bundle exec ruby -Itest
../grail/examples/campfire/testdata/inventory.rb models "$events"`
from the Once checkout. Supply the absolute path to a `go test -json`
log containing the mapped tests and their package results. Choose a suite
such as `models` or `controllers`, or use `all` for the union. This direct
check rejects every failure and skip, including packages without tests.

For the corresponding [room and search measurements](https://github.com/mbriggs/grail/blob/14d659ed/docs/archive/COVERAGE-HISTORY.md#campfire-message-page-costs),
run `go test ./examples/campfire/web -run '^$' -bench '^BenchmarkMessagePages$' -benchtime=30x -count=5 -benchmem`
from Grail's root. Adjust the Ruby script path if the checkouts are not siblings.
Use `-bench '^BenchmarkFullSearch$'` for a warm page of 100 search hits.
For the four-reader case, use `-cpu=4 -bench '^BenchmarkRichMessagePages$'`
in place of the single-reader benchmark flag. Each iteration measures
one burst of four authenticated requests.
For two concurrent posts alongside a room read and search, run
`go test ./examples/campfire/web -run '^$' -cpu=4 -bench '^BenchmarkMixedMessagePages$' -benchtime=500x -count=5`.
Each run checks that all 1,000 posts committed. Room and search benchmarks
check complete HTML and ordered message IDs on every read, including
warmup. The mixed room read can see zero, one or both writes from its
round. Search must always return the same seeded messages.

Use `-bench '^BenchmarkMessageDelivery$'` with `-benchmem -count=5` for
plain posts and mentions. Compare SQL calls for publishing once with the
calls for delivering the same rendered post to 1, 32 and 128 readers.
Each reader uses a separate session. The benchmark ends at the channel
callback, before the WebSocket write.

The [channel case map](testdata/channel-cases.txt) pairs Once channel tests
with Grail tests by package. Run `bin/rails test test/channels` in the
pinned Once checkout. Campfire checks idle sessions once a minute.
It checks the session and room membership in one query on
subscription and before each message or typing notification. Losing the
session closes the socket. Losing membership revokes the room channel.
The sidebar receives private refreshes in place of Once's unread payloads.

One [cable hub](../../cable/README.md) per web application wakes the
affected subscriptions after SQLite commits a local message, typing
change or disconnect. Readers still load committed history. They poll
every 100 ms for changes from a separate worker or another web process.

The [system case map](testdata/system-cases.txt) pairs each Once source
line with the suffix of a Grail `TestBrowser` test and describes the scope
of the comparison. The inventory checks the mapping without running the
tests. To replay the Grail side, configure Chromium and Playwright and
set `GRAIL_RAILS_ROOT` to the Rails checkout for the Action Cable client.
Then run `go test -count=1 -v ./examples/campfire/web -run '^TestBrowser'` from
the Grail root and check for skips.

The system tests need Chrome and a matching ChromeDriver. These runs
establish upstream behavior, including workflows still awaiting a port.
See [the comparison and limits](https://github.com/mbriggs/grail/blob/14d659ed/docs/archive/COVERAGE-HISTORY.md#fresh-campfire) for
the corresponding Go checks.
