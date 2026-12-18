# Campfire port ledger

The reference is the sibling `../once-campfire` checkout at `8a58768a38d3a6e77cdedcf4a0d39fef66e0fe93`. Source paths below are relative to that checkout. Its lockfile pins Rails `439aad5ac9b0af1c24ef0aa0ff05b0d07c9da9a7`. Use that lockfile for comparisons. The separate `../rails` checkout is useful for reading framework internals and may differ.

For each feature, follow the Rails request from route to persisted state. Run the corresponding upstream tests. Write a failing Go case, close any missing Grail capability, then exercise the complete request again. Keep business rules in Campfire. Run Stockroom alongside each framework change.

## Source map

This is a tree-wide source inventory with deeper review of the account, session, room and message paths. Counts include concerns and base classes. The [test inventory](TESTS.md) lists 146 upstream test files and 994 statically recognized test declarations.

| Area | What the reference uses | Implication for the port |
|---|---|---|
| Persistence | 64 model files, 22 migrations, 18 schema tables. SQLite uses immediate transactions, Unicode case folding and FTS5. | Keep cooperating chat records in one package. Translate each write invariant to PostgreSQL. A plain transaction alone cannot serialize two concurrent find-or-create operations. |
| HTTP | 56 controller files including 16 concerns. ApplicationController combines authentication, request state, authorization, response caching, browser and platform checks. | Pass a session explicitly to protected actions. Keep access decisions in the query. Postpone caching until tests establish the response varies correctly by viewer. |
| Presentation | 30 helper files, 109 ERB files and 8 Jbuilder files under app. Rooms render message fragments, sidebar frames and a composer. | Start with embedded html/template and ordinary forms. Retain meaningful field names and URLs. Share rendering between HTTP and later stream updates. |
| Browser | 31 stylesheets and 83 files under app/javascript, including 45 Stimulus controllers. Import maps load Turbo, Action Cable, Active Storage, Lexxy and highlighting. | Static assets can move directly under the license. The preview uses a small standalone script. Composer, catch-up and upload controllers depend on server protocols and DOM conventions. |
| Jobs and mail | Eight job files including the base class, three mailer files, Resque and Redis, Action Mailer and a separate web push pool. | Exercise Grail's transactional jobs and local mailbox on verification mail. Define idempotent boundaries before external delivery. |
| Live state | Nine channel files including two base files. Room streams, presence, read state, heartbeats and typing have separate responsibilities. | Recheck membership on subscription and revocation. Cover reconnects and multiple tabs. `lib/rails_ext/room_streams_are_authorized.rb` also constrains generic Turbo subscriptions. |
| Extensions | `config/initializers/extensions.rb` loads 14 Rails extensions. Others configure storage authentication, media processing, response caches and request policy. | Audit extensions per feature. Standard Rails documentation alone misses application-specific limits and authorization. |

## Rails comparison

Twenty-nine upstream files covering setup, sessions, welcome, invitations, mail, rooms, messaging and media passed in a temporary checkout using Ruby 4.0.10, the locked gems, SQLite and the test cable adapter. Including the five trace tests, the run passed 229 tests with 906 assertions and no skips. A separate reference run of the four channel files and the membership and room model tests passed 54 tests with 113 assertions and no skips. The runs overlap. [The inventory](TESTS.md) identifies which files ran.

[TestRailsTrace](campfire_test.go) compares the [recorded output](testdata/reference.json) against PostgreSQL. It checks nine ordered status and redirect pairs plus account name, administrator role, room name, openness and membership involvement. The room ID is normalized. This comparison does not assert identical markup, cookie encoding or all authentication behavior.

[TestInvitationTrace](invitation_test.go) compares [ten more responses](testdata/invitation.json), the new member role and the exact set of open rooms granted. It normalizes invitation codes and omits query strings. Separate tests cover address prefill, token expiry, reuse, forged form fields, stale invitations and policy changes during signup.

[TestRoomTrace](rooms_test.go) compares [eight responses](testdata/rooms.json) for shared room creation, conversion, self-removal, direct conversation reuse and cross-route access checks. It compares direct membership defaults and privacy and checks that both senders reach the same URL. The Rails tests include Turbo and rich media behavior outside this comparison.

The four upstream room controller files (open, closed, direct and involvement) passed 29 tests with 136 assertions and no skips in a separate run. [Room form tests](room_form_test.go) check an intentional Go behavior. Invalid submissions render an editable 422 response with the submitted name and selections among freshly authorized candidates. Malformed member IDs return 400. The domain checks permissions before validation.

[Involvement tests](involvement_test.go) exercise all 16 shared and four direct preference transitions. The Go UI offers the choices in the order of Rails’ `Rooms::InvolvementsHelper` in a select instead of a cycling bell. The [controller](web/involvement.go) requires exactly one well-formed body value.
Upstream `RoomScoped` loads the membership and room. The [Go lookup](chat/involvement.go)
selects the room ID, kind and preference together so a concurrent change
cannot mix choices from different snapshots.
Missing, repeated or malformed fields return 400. The write checks membership
and rejects values outside the room type’s choices with 422.
[Chromium](testdata/directs.mjs) submits every shared and direct choice
without JavaScript. A change across the invisible boundary publishes a user-specific refresh inside the transaction. Clients fetch the authorized sidebar instead of applying a Turbo prepend or removal. Hiding a room leaves membership and permalink access intact. External push delivery remains separate.

[TestMessageTrace](messages_test.go) compares [message lifecycle results](testdata/messages.json) for an empty timeline, a denied edit and deletion, an authorized edit and read, unread state, room counts and indexed text. The trace uses ordinary HTML redirects. [Stream tests](notices_test.go) request Turbo responses for create and delete and compare them with the live broadcasts.

[TestSearchTrace](searches_test.go) compares [recent terms and visibility](testdata/searches.json) before and after membership removal. The two upstream search files and the new trace passed 16 tests with 71 assertions and no skips. This run overlaps the earlier message tests.

Room search is a Grail extension. It shares the word rules from upstream `SearchesController#query` and `Message::Searchable.match_terms` with search across rooms. [TestSearches](searches_test.go) sends each query to both pages and the timeline endpoint. A nonempty filter containing only separators yields no matches. A NUL separates words. Invalid UTF-8 and queries over 1,024 bytes return 422. The raw byte limit applies before whitespace removal. Rails’ parameter parser rejects invalid encoding before the controller.

Campfire’s `Message#plain_text_body` uses Action Text fragment conversion when there are no inline attachments. [Grail](../../richtext/content.go) preserves quotation marks, nested list indentation and caption brackets in the message body. Under PostgreSQL’s C locale a leading curly quote can become part of a search word. The [search migration](db/migrate/20261213172000_search_message_words.sql) separates punctuation in the generated vector while retaining the original body. It rewrites the messages table and rebuilds its GIN index under an exclusive lock. [TestSearchDocumentUpgrade](searches_test.go) checks existing rows across rollback and upgrade. Unicode tokenization still depends on the database and locale.

[TestMediaTrace](media_test.go) compares the [attachment lifecycle](testdata/media.json) for a formatted caption, plain text, thumbnail availability, filename search after clearing the caption and removal. The Go test uses a generated JPEG. Other tests cover access revocation, failed replacement, byte limits and unreadable images.

| Reference | Go coverage |
|---|---|
| `app/models/first_run.rb`, `test/models/first_run_test.rb` | Administrator, Campfire account, All Talk, open room and membership. A forced membership failure rolls back the install. |
| `test/controllers/first_runs_controller_test.rb` | Allowed first visit, repeat prevention, avatar errors across redirect, ignored role and account parameters, one winner under five concurrent submissions. |
| `test/models/session_test.rb`, `test/controllers/sessions_controller_test.rb` | Sign-in, rejection, sign-out, cookie replay after logout, inactive user rejection. TestStaleSignIn changes the database after password verification and before session insertion. |
| `test/controllers/welcome_controller_test.rb`, `app/controllers/concerns/tracked_room_visit.rb` | Earliest room fallback and last visited room within current memberships. The test uses an existing room without membership to prove the boundary. |
| `test/controllers/users_controller_test.rb`, `test/controllers/accounts/join_codes_controller_test.rb` | Guest signup, duplicate addresses, role enforcement, open rooms only and administrator-only rotation. |
| `test/controllers/users/email_verifications_controller_test.rb`, `test/mailers/users_mailer_test.rb` | Identical public response for new and existing addresses, distinct mail, verification gate and no-mail fallback. |
| `test/controllers/rooms_controller_test.rb`, `test/controllers/rooms/{opens,closeds,directs}_controller_test.rb` | Access based on membership, administrator restrictions, conversion, membership revision, direct-only deletion route and immediate loss of access. |
| `test/models/room_test.rb`, `test/models/rooms/{open,direct,direct_concurrency}_test.rb` | Open room grants, immutable direct room kind, exact participant matching, concurrent creation, cleanup jobs and rollback. |
| `test/controllers/messages_controller_test.rb`, `test/models/message_test.rb`, `test/models/membership_test.rb` | Creator and administrator permissions, cross-room isolation, unread and read behavior, duplicate client IDs. |
| `app/models/room/messages_count.rb`, `test/models/room/messages_count{,_lifecycle,_tasks}_test.rb` | [Room counter tests](message_counts_test.go) cover bulk writes, moves, rollback, competing writers and repair after restore. PostgreSQL schema dumps preserve the trigger. The web process checks it on startup and the operator can force a recount. |
| `test/controllers/searches_controller_test.rb` | Search across current memberships, repeat a term, trim and clear personal history. |
| `test/models/message/{creation,pagination,searchable}_test.rb` | Atomic message creation, counts and search, rollback, imports without unread updates, stable pagination. |
| `test/helpers/{content_filters,rich_text_helper}_test.rb`, `test/models/action_text_attachment_test.rb` | Formatting, plain text extraction, safe links and edit rendering. Inline Action Text attachments are outside the Go scope. |
| `test/models/message/attachment_test.rb`, `test/controllers/active_storage_{authentication,processed_representations}_test.rb` | One file per message, size limit, precomputed thumbnails, session and membership checks. |

To refresh the fixtures, start in this directory. Use a disposable checkout since Rails test tasks initialize SQLite and load fixtures. Set up Ruby and the locked bundle there first.

```sh
export REFERENCE=/path/to/disposable/once-campfire
export GRAIL_TRACE="$PWD/testdata/reference.json"
export GRAIL_INVITATION_TRACE="$PWD/testdata/invitation.json"
export GRAIL_ROOMS_TRACE="$PWD/testdata/rooms.json"
export GRAIL_MESSAGES_TRACE="$PWD/testdata/messages.json"
export GRAIL_MEDIA_TRACE="$PWD/testdata/media.json"
export GRAIL_SEARCHES_TRACE="$PWD/testdata/searches.json"
cp testdata/searches_test.rb "$REFERENCE/test/integration/grail_searches_test.rb"
cp testdata/media_test.rb "$REFERENCE/test/integration/grail_media_test.rb"
cp testdata/messages_test.rb "$REFERENCE/test/integration/grail_messages_test.rb"
cp testdata/rooms_test.rb "$REFERENCE/test/integration/grail_rooms_test.rb"
cp testdata/invitation_test.rb "$REFERENCE/test/integration/grail_invitation_test.rb"
cp testdata/reference_test.rb "$REFERENCE/test/integration/grail_reference_test.rb"
(
  cd "$REFERENCE"
  PARALLEL_WORKERS=1 bin/rails test test/integration/grail_reference_test.rb \
    test/models/first_run_test.rb test/controllers/first_runs_controller_test.rb \
    test/models/session_test.rb test/controllers/sessions_controller_test.rb \
    test/controllers/welcome_controller_test.rb \
    test/integration/grail_invitation_test.rb test/controllers/users_controller_test.rb \
    test/controllers/users/email_verifications_controller_test.rb \
    test/controllers/accounts/join_codes_controller_test.rb test/mailers/users_mailer_test.rb \
    test/integration/grail_rooms_test.rb test/controllers/rooms_controller_test.rb \
    test/controllers/rooms/{opens,closeds,directs,involvements}_controller_test.rb \
    test/models/room_test.rb test/models/rooms/{open,direct,direct_concurrency}_test.rb \
    test/integration/grail_messages_test.rb test/controllers/messages_controller_test.rb \
    test/models/message_test.rb test/models/membership_test.rb \
    test/models/message/{creation,pagination,searchable}_test.rb \
    test/integration/grail_searches_test.rb test/controllers/searches_controller_test.rb \
    test/integration/grail_media_test.rb test/helpers/{content_filters,rich_text_helper}_test.rb \
    test/models/{action_text_attachment,message/attachment}_test.rb \
    test/controllers/{active_storage_authentication,active_storage_processed_representations}_test.rb
)
go test -count=1 -run 'TestRailsTrace|TestInvitationTrace|TestRoomTrace|TestMessageTrace|TestMediaTrace|TestSearchTrace|TestRoomRoutePrecedence' .
```

Review fixture changes before accepting them. The Go test needs GRAIL_TEST_URL.

## Framework gaps and deliberate differences

| Need | Decision and status |
|---|---|
| Multipart form binding | Added [web.FormsWithLimit](../../web/csrf.go) and tests for CSRF, method overrides and a total request limit. Existing web.Forms callers retain 64 KiB. |
| Session and request state | Application-owned opaque random cookie with SHA-256 digest in PostgreSQL, bcrypt passwords and explicit session parameters. Rails signs its token cookie. Go creates the initial session inside the setup transaction. |
| Validation across redirects | [Destination cookies](web/first_run.go) carry editable codes for fixed presentation text. A GET for one screen leaves notices for other screens intact. Sign-in errors render directly. |
| Uploads | New avatars store only the display PNG, scaled to fit 512×512 without enlarging small images. Existing rows retain their dimensions. It accepts PNG, JPEG, WebP and the first frame of GIF, up to 16,384 pixels per axis, 16 million pixels total (8 million for 16-bit PNG) and a 6 MiB total request. Rails uses Active Storage and a 250-million-pixel guard. Signed URLs and external storage remain open. |
| Associations | The creator FK generates Users.Rooms. The two read-only paths in [grail.json](grail.json) follow memberships. Actual visibility follows Users.RoomsThroughMemberships. Messages expose no generated link writes. [AccessibleRooms](chat/room.go) names that distinction and LandingRoom orders by last visit using a typed CASE expression. |
| PostgreSQL concurrency | A constrained singleton key selects one installer. Credential rechecks take a shared lock before inserting a session. Shared room changes lock the singleton account against concurrent signup. Direct creation takes a transaction advisory lock on sorted, deduplicated participant IDs, then compares the exact set in memberships. [The lookup](chat/direct.go) locks only the matching room so [a second writer](../../COVERAGE.md#targeted-row-locks) can update the membership. All workers must use this creation path. |

## Embedded assets

Campfire [loads](web/routes.go) public files once. Signup and sign-in
images use [fingerprinted URLs](../../web/README.md#public-assets).
The avatar preview and the shared scripts and stylesheet use stable
URLs with content validators. Browsers check those files before reuse.
A rolling deployment can serve different revisions from different instances.

The [rollout test](web/testdata/assets.mjs) keeps a partly filled setup
form open while a second tab loads each combination of old and new
avatar script and stylesheet. The old tab can finish signup against
the replacement handler. Keep adjacent releases compatible with the
same markup and form fields. An incompatible change needs a staged
transition or versioned URLs with older bytes retained during rollout.
Revalidation cannot upgrade code already running in a tab.

## Account settings

Upstream `accounts/_setting.html.erb` submits one inverted hidden value
when a switch changes. Grail saves [three settings](web/templates/invite.html.grail)
together. Each uses the order from Rails' `Tags::CheckBox` and
`form_helper_test.rb`. [The controller](web/invitations.go) accepts
`0` or `0,1` in that order. Omission preserves the setting. A malformed
pair or a file under a setting name rejects the entire update before
the domain operation. A previously
open form with the old checked-first order needs a reload.

## Invitation recipients

Upstream `Users::EmailVerificationsController` strips and lowercases a
single address before checking Ruby's mailto pattern and rate limits.
[Campfire](chat/registration.go) rejects malformed UTF-8 before Go can
replace it during lowercasing, then checks the normalized address with
the [outbound encoder](../../mailer/message.go). This preserves
Campfire's support for Unicode addresses within the encoder's byte limit.
Registration, profile changes and the reset form use the same check.
Malformed addresses receive a bad request on the reset form. Valid
addresses get the same notice regardless of account existence.

[TestVerificationLifetime](invitation_test.go) bounds the 24-hour window
by PostgreSQL clock samples around token creation inside a worker transaction.
Preview and signup use the same database clock. Signup checks expiry after
waiting for the token row and rolls back consumption on rejection. Before
this change, setting the application clock one hour behind PostgreSQL in
a test overlay let an expired link open the signup form.

[TestVerificationRecipient](invitation_test.go) checks that invalid
input reaches neither a verification worker nor a new registration.
Following upstream `UsersMailerTest`, the existing-account message
offers both sign-in and password recovery. [TestPasswordResetRecipient](password_reset_test.go)
registers a 980-byte address, decodes both URLs from quoted-printable
mail and opens the reset link delivered by the worker. This boundary
belongs to the trial encoder. The tests exercise HTTP handlers and local
capture. External providers and browser email controls can impose
additional limits.

## Profile edits and session rotation

[Cross-tab requests](profile_test.go) exercise password rotation, sign-out
and replay of the old cookie and form token. Stale forms fail CSRF checks
after the shared cookies change. Replaying the old pair reaches session
lookup, which rejects the revoked session. Profile and account settings
have separate notices. Concurrent requests to the same screen can still
see the same notice. No cookie grants permission or carries submitted text.

Upstream Campfire uses header-only forgery protection. Grail's
[room scripts](web/assets/messages.js) send the masked document token
in `X-CSRF-Token` for read receipts and [boosts](web/assets/boosts.js).
Both use same-origin fetches. Native forms keep their own hidden inputs.
Document metadata stays outside frames and shared message cards.
Campfire has no document nonce policy and emits no CSP nonce tag.

A separate run of `test/controllers/users/profiles_controller_test.rb` and
`test/models/session_test.rb` passed 28 tests with 135 assertions and no skips
on the locked Rails version. The [Go scenarios](profile_test.go) exercise
the same operations through forms, PostgreSQL and a WebSocket. These are
separate suites. The Rails cases also cover browser install instructions,
JSON challenges and push subscriptions, which remain open in Go.

The [controller](web/profile.go) takes identity from the authenticated
session. It distinguishes omitted fields from a cleared bio and a blank new
password. It counts every nonempty password challenge, including whitespace,
and rejects repeated scalar fields. The [operation](chat/profile.go) checks
the challenge only for a password change or a change to the normalized email.
It rechecks the credential snapshot and session after locking the user.
Omitted attributes keep their current database values.

The [appearance controls](web/templates/profile.html.grail) sit outside the
profile form. Like upstream `ColorSchemeHelper`, the browser accepts
light and dark overrides and follows the device for any other cookie
value. The [head script](web/assets/appearance.js) applies the preference
before the stylesheet loads. This costs one blocking asset request.
Without JavaScript the controls stay hidden and CSS follows the device.
The preference never changes the account or enters the profile POST.

[Chromium](testdata/appearance.mjs) exercises the two scenarios from
`test/system/choosing_a_color_scheme_test.rb` with full page loads and
a visibility event after a second tab changes the cookie. Upstream
also checks a Turbo visit that preserves the document. Grail keeps its
own background palette and uses the upstream theme metadata.

This adds 45 net application lines across templates, CSS and JavaScript.
Framework code, generated code, public APIs and SQL are unchanged.
Three alternating `BenchmarkProfileRender` pairs with a Go overlay
against bd7ae6d on Go 1.27.3 darwin/arm64 measured median render times
of 7.43 → 7.69 µs with no rooms and 56.33 → 56.38 µs with 50 rooms.
Allocations changed from 121 to 120 (+1,679 bytes) and 1,185 to 1,183
(+169 bytes) respectively. The web archive grew by 3,404 bytes.
Rebuild time and browser paint latency remain unmeasured.

The profile shows the current avatar. Like upstream Users::AvatarsController,
removal acts only on the signed-in user. Only DELETE /users/me/avatar is
mounted for removal. A separate form keeps unsaved profile fields out of
that request. The application locks the active user and session in profile
edit order and deletes the avatar row in one transaction. The image adds
one authenticated GET with one projection query. The delete adds two
locking reads and one DELETE inside the transaction after authentication.
The [lifecycle test](profile_test.go) also checks replacement visibility.
This adds 41 application lines including markup, with no framework,
generated code or public Grail API changes. Build and allocation changes
are unmeasured.

Rails uses a password digest callback to revoke sessions and starts another
session after saving. Campfire in Go commits the edit, avatar, revocations
and replacement session together. Failure of that last insert preserves
the old sessions. Two concurrent password changes from the same session
can produce only one committed rotation. Other credential writes must
also explicitly revoke sessions. Direct database writes bypass the operation.

After commit the handler requests a reconnect for each revoked session.
Delivery shares a one-second timeout across devices. A cable failure leaves
the edit and revocations committed. The periodic session check remains the
fallback. Closing a socket cannot guarantee that a browser has received
the replacement cookie yet.

## Session activity

Upstream `Authentication::SessionLookup` caches a session and its user
together and accepts only active users. Grail checks the digest and user
status in [one PostgreSQL statement](chat/session.go). With a separate
preload, a revoked session could inherit a role granted in the same commit
as its deletion. [The HTTP test](session_snapshot_test.go) commits that
change on a second connection immediately after the first query.

The join uses the generated tables' pinned projections and pgx positional
decoding in the same order. Only these complete rows use the application's
generated snapshot functions. They are private to the model package.
A [revision check](session_snapshot_test.go) compares every field with a
named preload. See [cost and limits](../../COVERAGE.md#sessions-across-tabs).
Revocation can still follow the read. Sensitive writes need their own
authorization check inside the transaction.

Upstream `Session#resume` checks a one-hour interval before recording the
device. Two Grail requests could both pass that check and the waiting
request would overwrite the first update. [Resume](chat/session.go)
now matches the observed activity timestamp in the write. It reloads the
session and owner after the write attempt, including when another request
won. A refresh adds one conditional update and one joined read. The [concurrency
test](session_activity_test.go) checks the stored device and the session
returned across refresh, rollback, sign-out and ban.

## Returning after sign-in

The Rails authentication generator and upstream Campfire's Authentication
concern store request.url in the session and delete it on successful
sign-in. [Campfire](web/sessions.go) signs a root-relative path and query
for 15 minutes. It ignores Host, forwarded hosts and submitted return
parameters. A top-level GET with `Sec-Fetch-Dest: document` can set the
cookie. Turbo frames, background fetches and writes leave it alone.
A root visit or invalid or oversized destination clears it. Local paths
must fit 2,048 bytes and the signed value must fit 3,800 bytes.

Failed login keeps the destination. Both ordinary login and a successful
[password reset](testdata/password_reset.mjs) return there when completed
in the same browser. First run and invitation signup go home. Establishing
a session or signing out clears the cookie. A copied value can be
replayed until expiry. The destination authorizes the new session
independently. [Chromium](testdata/return_after_login.mjs) exercises
the failed login, background request and successful return. [HTTP
checks](web/return_path_test.go) cover token purpose, expiry and path
validation. [Proxy checks](proxy_test.go) cover the host-only TLS cookie.

## Password resets

The upstream session password reset controller, user password reset and
password mailer suites passed 14 tests with 53 assertions and no skips.
[Go scenarios](password_reset_test.go) exercise the browser endpoints,
queue, local mailbox and two concurrent PostgreSQL transactions. The
[Chrome test](testdata/password_reset.mjs) opens a delivered link, sets
a password, edits the profile, tries the used link in a second browser
context and signs in with the new password.

Rails generates a signed token bound to the password salt. The Go
[delivery job](chat/password_reset.go) checks the requested user and
address under a shared lock. It creates a random capability, stores a
digest and captures the message in the transaction that acknowledges the
job. PostgreSQL starts the 15-minute clock at delivery. The development
mailbox itself necessarily contains the usable link. The worker chooses
the origin. The form posts back to the same path and sends no referrer.
Grail reports the route pattern. Any proxy logging concrete URLs must
redact this path too.

The [migration](db/migrate/20261214001000_create_password_resets.sql)
revokes all delivered links on credential changes, bans, deactivation
and bot conversion. A reset checks the digest before hashing a password,
locks the eligible user and consumes the link using a fresh statement at
Read Committed. The deadline applies when PostgreSQL deletes the token.
A second reset must wait and then find its link gone. The winning transaction saves the new digest, deletes the
old sessions and creates the replacement. A failed final insert restores
the original state, including the link. Recovery reuses the profile
flow's post-commit socket disconnects.

[TestPasswordResetExpiryDuringLockWait](password_reset_test.go) holds the
token row unchanged on a second connection. PostgreSQL confirms that
redemption is waiting before expiry, then releases the row after the
deadline. With the clock check in the DELETE predicate both original
runs changed the password. Checking the database clock in RETURNING
rejects the late redemption and rolls back the deletion. The original
password and session still work. A timely deletion can commit later.

Known and unknown addresses receive the same redirect and notice. The
tests cover these observable results and job eligibility. They make no
claim of equal response time. HTML mail, SMTP delivery, push subscription
revocation and compatibility with existing Rails tokens remain open.

### Reset delivery order

Upstream `PasswordsMailer#reset` reads the user's address when the job
runs. Grail also requires that address to match the original request.
[TestPasswordResetDeliveryRace](password_reset_test.go) holds a change
to the email address or account status open until PostgreSQL confirms
that delivery is waiting. Once the change commits the worker consumes
the job without issuing a link.

For the reverse order, block capture after the token insert. Verify
with `pg_blocking_pids` that the worker is waiting for the capture table
and the user update is waiting for the worker. Release capture. The mail
survives, but the waiting update revokes the newly committed token.
Replacing `FOR SHARE` with `FOR KEY SHARE` in a temporary Go overlay
passed both email cases and failed both bans. The unique email address
is a key. A status update can proceed under a key-share lock.

## Room administration

Only members can reach a room. Creators and administrators can edit shared rooms they belong to. Direct conversations always include the sender. The direct deletion endpoint permits any participant to remove the conversation for everyone. A PostgreSQL trigger also blocks changing a direct room’s kind. The Go forms require a nonblank shared name and at least one active member for a closed room. Shared edit forms are restricted to managers.

Room deletion closes open rooms, revokes all memberships and enqueues
cleanup in one transaction. The worker locks the room before checking for
members in a separate statement. This lets a recent rejoin become visible
after the lock wait. PostgreSQL cascades deletion to messages in one
transaction per empty room. Upstream Campfire destroys messages one at
a time, so any future per-message cleanup needs separate consideration.

The sidebar uses a batched association preload for direct participants.
[Sidebar ordering](rooms_test.go) exercises the two sections through
`GET /rooms/1`. Upstream `Users::SidebarsController` merges room filters
into two membership queries. Grail uses one authorized room query with a
conditional sort key. Direct conversations sort by descending room update
time, shared rooms by lowercased name, with ID as a final tiebreaker.
A new message moves an already unread direct up on the next render.
The six upstream sidebar tests passed with 19 assertions and no skips
on seed 49112. This comparison covers rendered order. Reordering an open
sidebar from a delayed socket notice is a separate browser behavior.

## Filtering closed-room members

Upstream `test/system/filtering_people_test.rb` and `test/controllers/rooms/closeds_controller_test.rb` passed 12 tests with 60 assertions and no skips. See `app/views/rooms/closeds/{_form,_user}.html.erb`, `Rooms::ClosedsController` and `filter_controller.js`.

On creation the form includes the creator as a hidden member. On edit, current members come first and the creator can remove themselves. This is a form convention. As in the upstream controller, a direct POST uses the submitted member IDs. The Go operation requires at least one active member.

The [browser comparison](testdata/filter_people.mjs) checks an empty
selection and a two-person selection. Rails' multiple select helper
prepends a blank value by default. That produces an invalid member ID
here. A separate presence marker preserves the IDs but adds no information
this operation needs. Like upstream's `check_box_tag` list, Grail submits
only selected IDs. Clearing every checkbox returns 422 with no boxes
selected. Reopening the editor shows the unchanged membership.

With more than 20 active candidates, the [filter](web/assets/filter-people.js) hides unmatched names while leaving their checkboxes enabled. It matches literal, case-insensitive substrings on the page without a database round trip. [Chrome](testdata/filter_people.mjs) checks all six upstream searches, punctuation, no matches, pressing Enter without submitting, and membership after creating and editing under a filter. [Form tests](room_form_test.go) cover the visibility threshold and rejected submissions.

## Starting direct conversations

Upstream `test/system/starting_pings_test.rb` and `test/controllers/rooms/directs_controller_test.rb` passed seven tests with 30 assertions and no skips. Compare `app/javascript/controllers/autocomplete_controller.js`, `app/javascript/lib/autocomplete/{autocomplete_handler,selection}.js` and `app/views/rooms/directs`.

The [picker](web/assets/directs.js) searches the first directory page after 300 ms without typing. It excludes the sender and selected IDs. A new search cancels the previous lookup. Each selection submits one `user_ids[]` value. Pending text must be selected or cleared before submission. The [room operation](chat/direct.go) always adds the sender and resolves the exact participant set. As in the upstream controller, an empty set of additional participants creates a private note.

For more than 20 matches, refine the query or use the full checkbox list. Switching to that list starts a fresh selection. This fallback works without JavaScript and loads IDs and names for every other active person. [Chrome](testdata/directs.mjs) checks keyboard and pointer selection, removal, failed search, details from each participant's perspective, a private note and reuse of the same conversation without JavaScript. The same scenario checks that both recipients see the new conversation in their open sidebars. PostgreSQL membership notifications trigger a fresh authorized read through the existing room channel.

## Routing and message delivery

The Journey router in `../rails/actionpack/lib/action_dispatch/journey/{routes,router,route}.rb` filters by path and verb and orders matches by declaration precedence. Its static lookup excludes routes shadowed by earlier dynamic matches. HEAD falls back to GET. Campfire declares nested messages before the room administration namespace in `config/routes.rb`. For example, Rails recognizes `GET /rooms/opens/messages` as the message index with room ID `opens`. Grail rejects that nonnumeric ID with 404.

Using one Go mux panicked at registration on `GET /rooms/opens/{id}`
and `GET /rooms/{id}/messages`. Trying the administration mux directly on a
miss lost the primary methods. For example, `OPTIONS /rooms/opens` advertised
only POST, omitting DELETE, GET and HEAD. Keep the combined method check. [Campfire routes](web/routes.go) try nested resources and @ permalinks before room administration.
[The Journey comparison](web/room_routes_test.go) checks both GET and HEAD.
A literal slash separates segments before decoding, so `not%2F@43` is
one segment and cannot match the anchor prefix. ServeMux also accepts
`%4043` as an alias for `@43`. The Rails comparison uses a literal @.
For unmatched methods, [TestRoomMethods](web/routes_test.go) checks that Allow covers both muxes and unknown paths return 404. Within each mux, Go specificity still applies. [TestRoomRoutePrecedence](messages_test.go) checks literal paths, HEAD, nested edits and the `/rooms/1/@43` permalink against the cases in [the Rails trace](testdata/messages_test.rb). [Resource scopes](../../web/README.md#resource-routes) register the method patterns on those muxes. [Message handlers](web/messages.go) share ID parsing with attachment endpoints. The inherited session filter runs before parsing. Writes still check membership and management permissions inside the domain transaction. Account settings now accept both PATCH and PUT through the same authenticated action.

[Search across rooms](chat/search.go) filters by membership before taking the newest 100 hits by message ID. The PostgreSQL test places 1,100 newer matches in a private room. Upstream SQLite uses an FTS5 probe and fallback. The PostgreSQL simple dictionary and SQLite Porter tokenizer differ on stemming. Both treat operator words as text. Grail limits raw input to 1,024 bytes, replaces punctuation with spaces, rejects empty submissions with 422 and redirects successful writes with 303. A per-user row lock serializes saves and clears. A unique constraint prevents duplicate terms for the same user.

The [message transaction](chat/message.go) locks the room and rechecks membership before writing. PostgreSQL triggers maintain counts and a stored tsvector indexes plain text using the simple configuration. Plain search treats operator words as terms. Pages sort by creation time then ID. Shared rooms preserve the first unread timestamp. Directs advance it on each new message. Imported history skips unread updates. Visible browsers acknowledge the current tail explicitly, with a guard against clearing newer messages. An active presence lease also excludes the member from unread updates until all tabs leave or expire.

## Rich text and attachments

- Compare `../rails/actiontext/app/helpers/action_text/content_helper.rb`, `../rails/actiontext/lib/action_text/plain_text_conversion.rb`, Campfire’s `app/helpers/content_filters` and `app/models/message/attachment.rb`. The browser sends HTML with `message[format]=html`. [richtext.Parse](../../richtext/content.go) rebuilds a subset of formatting tags, retains HTTP(S) links and code language hints and extracts searchable text. Pasted article, aside, footer, header, main, nav and section elements retain their children while dropping the wrappers and their attributes. Other unsupported elements still lose their subtrees. Stored markup is filtered again at display. Existing plain submissions are escaped as before.
- Compare `../rails/activestorage/app/models/active_storage/{attachment,blob,filename}.rb` and Campfire’s `app/controllers/concerns/active_storage_processed_representations.rb`. The example owns one original and an optional PNG thumbnail per message. A separate table keeps file bytes out of list queries. Replacements commit with the message and deletion cascades. Each download and preview checks membership when fetching its bytes. Browser uploads go through the application. There are no public blob URLs or direct uploads.
- The demo caps originals at 5 MiB and uses the avatar dimension limits for decoding. Empty GIF frames and over-limit images remain download-only. Preview generation runs before the write transaction, bounded to 1200 by 800. Original files are served as downloads, including damaged inputs. External storage, video processing, shared blobs and asynchronous variants need their own lifecycle and failure tests.

### Download cost and revocation

[Download](chat/attachment.go) reads up to 1 MiB in one query for small
representations. Larger ones start with a 512-byte prefix for type detection.
The [handler](web/files.go) uses ServeContent to select the range.
Subsequent reads reuse a 1 MiB buffer. A short range in the middle of a
file can still fetch up to 1 MiB. PostgreSQL may also decompress more
than the requested slice.

Each refill checks membership ID, message timestamp and the PostgreSQL
file tuple (xmin and ctid). The tuple is a short-lived check within one
download. A table rewrite can terminate a stream. Revocation cannot
recall bytes already fetched. If the next read fails after headers went
out, the server aborts the response. The HTTP handler uses a pool and
returns its connection before sending each chunk.

[BenchmarkAttachment](chat/reads_test.go) used a 5 MiB random original
on local PostgreSQL. Medians of three 350 ms runs on an Apple M5 Pro,
Go 1.27.3, GOMAXPROCS=3, exclude HTTP and network latency to a remote DB.

| Read | Queries | Time | Go bytes allocated | Allocations |
| --- | ---: | ---: | ---: | ---: |
| Buffer original | 1 | 5.08 ms | 6,459,418 | 13 |
| 256 KiB chunks | 21 | 6.01 ms | 315,151 | 387 |
| 1 MiB chunks | 6 | 5.37 ms | 1,335,664 | 117 |
| Final 4 KiB with 1 MiB chunks | 2 | 46.8 µs | 8,177 | 44 |

The 1 MiB choice limits memory while avoiding fifteen more round trips
on a full read. It adds no migration, generated method or framework API.

### Picture sharing

All six cases in Campfire’s `test/system/sharing_files_test.rb` passed with 28 assertions. Its `lightbox_controller.js` and `web_share_controller.js` keep a downloaded file for one more gesture when the first share loses user activation. [Grail’s viewer](web/assets/picture.js) gives each opening its own download and retry. Closing it or replacing the message drops that state. The second gesture reuses bytes already delivered to the browser and makes no new authorization request.

Rails’ `activestorage/app/controllers/active_storage/blobs/proxy_controller.rb` addresses a blob by signed ID. Grail’s message URL can point to a replacement. The [file handler](web/files.go) checks the requested message timestamp against the same snapshot as membership and file bytes. A stale timestamp returns 404. Only a generated PNG is displayed. Sharing requires a filename extension matching the detected original image type.

[Chrome](testdata/sharing.mjs) exercises live uploads, original bytes and name, refusals, duplicate clicks, stale retries, blocked downloads, mismatched types and removal during download. Both suites simulate the native share sheet. OS delivery, progress percentages and non-image sharing remain unverified.

### Audio playback

Upstream `app/helpers/messages/attachment_presentation.rb` renders native audio controls for an audio blob. `audio_player_controller.js` adds a named toggle, duration and seek slider. The upstream Chrome case in `test/system/playing_audio_messages_test.rb` passed with nine assertions. [Grail’s Chrome scenario](testdata/audio.mjs) checks a streamed MP3, seeks to one second, observes playback advance, pauses, reloads and checks a mislabeled text file. The [fixture](testdata/tone.mp3) is a locally generated two-second 440 Hz sine wave.

Grail uses the filename extension as a playback hint and lets the browser decode the recording. [The player](web/assets/audio.js) requests metadata when visible. Native controls remain available without JavaScript and the download link survives decoder failure. Playback uses the authorized attachment URL with the same binary download headers. [Range tests](media_test.go) check exact bytes, invalid offsets and membership revocation against the single-range behavior in Rails’ `activestorage/test/controllers/blobs/proxy_controller_test.rb`. Campfire accepts one range, matching Active Storage’s default. Server-side duration analysis, codec detection, voice recording and cross-browser verification remain open.

## Framework references

- Rails rate limiting uses Active Support cache counters. See `../rails/actionpack/lib/action_controller/metal/rate_limiting.rb` and `../solid_cache/lib/solid_cache/store/api.rb`. [web.RateLimit](../../web/limit.go) uses [shared PostgreSQL counters](../../cache/postgres.go) with a fixed expiry from the first hit. Login and verification each allow ten attempts per IP per three minutes. Verification also allows three per normalized address per fifteen minutes.
- See `../solid_queue/lib/active_job/queue_adapters/solid_queue_adapter.rb` and `app/models/solid_queue/ready_execution.rb` in that checkout. [job.Queue](../../job/queue.go) accepts immediate, scheduled and bulk work. Jobs use the caller’s PostgreSQL transaction. A worker locks one ready row with SKIP LOCKED and commits local delivery with acknowledgement. Stockroom exercises bulk enqueue through COPY.
- Rails signs verification tokens. Campfire for Grail stores a digest bound to the invitation code and consumes it inside the signup transaction. The local mailbox retains the plain link. External delivery would need its own retry and deduplication policy.
- For live delivery, compare `../solid_cable/lib/action_cable/subscription_adapter/solid_cable.rb` and `app/models/solid_cable/message.rb`. [Grail cable](../../cable/README.md) shares a PostgreSQL listener per process. The [SSE fallback](web/events.go) and legacy RoomChannel signal a fresh authorized read. The [socket test](socket_test.go) covers room removal, resubscription and logout. Grail disconnects the signed-out session. The [profile flow](#profile-edits-and-session-rotation) requests reconnection for all revoked sessions after a password change.
- Compare Campfire’s `app/models/message/broadcasts.rb` and `app/views/messages`. A PostgreSQL trigger retains the action and message ID on the room topic, including for direct SQL writes. The [renderer](web/message_stream.go) reads current content and shares a load only while it is in flight. Each socket still checks the session and membership before delivery. The client replaces the whole article on edits where Campfire updates its presentation. Reconnects and historical views fetch current HTML. [Browser tests](testdata/live.mjs) check the draft, scroll position, pagination and network requests.

### Presence and typing

Compare the upstream `PresenceChannel`, `TypingNotificationsChannel`, `Membership::Connectable`, `presence_controller.js` and `typing_tracker.js`. Rails tracks a membership count with a shared expiry. [Grail](chat/presence.go) gives each subscription its own expiry and binds it to the original session and membership. Rejoining requires a new subscription. Typing updates use coalesced PostgreSQL notifications and a fresh query for active typists. A rapid start and stop can collapse into no visible indicator. Read receipts use the retained cable log. [Socket tests](socket_test.go) cover cross-server delivery, independent tab cleanup, unread suppression, expiry and revocation. The [Chrome test](testdata/live.mjs) checks the composer, self-filtering, reconnect and message delivery.

All four upstream presence system tests passed in Rails (15 assertions).
Rails briefly counts a hidden page on reconnect because subscribing
marks it present. Grail subscribes only when following the visible live
tail. A hidden reconnect therefore leaves unread messages unread.
[The presence test](testdata/presence.mjs) uses two Chrome sessions and
checks WebSocket commands against committed PostgreSQL leases and unread
state. It advances the browser's clock across the five-second visibility
delay while the server runs in real time. Incoming messages during a
brief switch must leave the existing subscription intact.

### Signed streams and unread events

[Room stream authorization](web/streams.go) follows `RoomMessagesChannel` and `lib/rails_ext/room_streams_are_authorized.rb`. The signed name identifies a room. An active membership authorizes each subscription. The general Turbo channel only accepts recognized sidebar names. [Tests](notices_test.go) use a Rails-generated token and exercise an unsigned name, conflicting room ID, the stock channel and revocation.

[Message delivery](web/message_stream.go) checks each viewer’s original session and membership after rendering. Concurrent checks share a PostgreSQL query in groups of up to 64. Each group closes before its query starts. A later check always takes a fresh snapshot. Revocation after a check can still race the socket write.

[TestRevocationDuringMessageRender](web/message_stream_test.go) reads a
real replacement event, pauses the first query, then removes and restores
a membership on another connection. An authorized peer receives the edit.
The original visit gets no HTML during rendering or on replay. A temporary
overlay that checked only before rendering delivered the article to the
old visit in all three runs. The test seeds a slot directly and checks
that neither its token nor its untrusted caption reaches the peer.
The [signed mention replay](#replaying-a-mention) checks valid slots separately.

### Replaying a changed message

[TestMessageReplay](web/message_stream_test.go) reuses a retained replacement
after an edit removes a file and again after deletion. The old five-second
cache returned the draft and its attachment link both times. A completed
render now releases its entry. A later replay pays three reads for a plain
message or one for a deleted message, plus the visit check. Overlapping
renders can still share a read that precedes an edit.

Medians over three runs of 200 fresh events on local PostgreSQL, Go 1.27.3,
M5 Pro, GOMAXPROCS=6. Each cell shows the old cache → in-flight sharing.

| Viewers | µs/event | Queries/event | Bytes/event | Allocations/event |
| ---: | ---: | ---: | ---: | ---: |
| 1 | 126 → 125 | 4 → 4 | 21,914 → 21,160 | 261 → 257 |
| 32 | 262 → 257 | 20.41 → 19.16 | 64,374 → 60,895 | 1,040 → 972 |
| 128 | 433 → 432 | 36.09 → 35.54 | 145,699 → 144,499 | 1,979 → 1,951 |

Scheduling affects both batching and elapsed time. These runs show similar
fan-out costs. Removing seven net production lines from Campfire left public
concepts, framework and generated code unchanged. Build cost was unmeasured.

With `GRAIL_TEST_URL` set, run `go test ./internal/campfirepg/web -run '^$' -bench BenchmarkMessageDelivery -benchtime=200x -count=3 -benchmem -cpu=6` to measure rendering and authorization for 1, 32 and 128 distinct viewers. The query count varies with scheduling. Log polling and WebSocket writes are outside the measurement.

[Unread fan-out](chat/notices.go) follows `Message::Broadcasts` and `BroadcastUnreadRoomJob`. Grail enqueues in the message transaction and commits each broadcast batch with its job acknowledgement. A [typed reference](../../job/README.md#job-arguments-and-record-references) reloads the message before every page. A [continuation](../../job/README.md#resumable-jobs) stores the last membership ID separately from the message key and resumes the same job. Existing queued pages still accept After as the starting position. Deleting the message before execution produces a discard event. The socket checks the original membership again before delivery. The browser compares timestamps across the read and unread streams. A read wins a tie. Direct conversation reordering and the full upstream system suite remain open.

Campfire’s `rooms_list_controller.js` reloads the sidebar when the unread channel connects. Grail establishes both notice cursors before subscribing to the room, whose first frame triggers the refresh. This covers changes between page render and subscription with one request. Notices received during the request are replayed over the returned sidebar. [The Chrome test](testdata/live.mjs) holds two real responses while a message arrives and a second tab reads it. It checks both snapshots, the resulting badges and delayed, tied and later notices. The upstream `system/unread_rooms_test.rb` and `channels/unread_rooms_channel_test.rb` passed together in Rails (7 tests, 51 assertions).

## Live alerts

Upstream `Message::Mentionee` identifies signed references and
`Room::MessagePusher` filters device subscriptions. Campfire uses the
same preference rules for [live Cable alerts](web/cable.go). Only tabs
with a live connection receive alerts. Offline Web Push, device registration
and provider retries remain [product work](#campfire-product-backlog).

The worker adds the message ID to its existing private unread event.
An old event without that ID can still update a badge. At delivery the
socket checks the original membership, session, active account, presence,
preference and current message in one PostgreSQL statement. The sender
receives no alert. Mentions require a verified slot for the receiving user.
Plain @names and unsigned labels do not qualify. A later unread cannot
revive an alert from before the last read. Authorization holds at the
statement snapshot. It cannot recall a frame already sent.

[Delivery tests](web/inline_test.go) exercise all four preferences,
a ban, presence and rejoining the conversation after reading.
[TestAlertRetry](notices_test.go) rejects the Cable insert in PostgreSQL,
checks rollback and retries the same job. Editing away the mention leaves
the unread update intact. Removing the membership prevents both.
[Chromium](testdata/live.mjs) picks a recipient in the composer and checks
the alert link in another room while a sidebar response is delayed.
A second tab clears the alert by reading the room. Only the room ID,
timestamp and optional alert flag reach the browser.

This adds 75 net application lines with no framework, generated or schema
changes. It reuses the room preference, worker and unread channel.
The delivery check still takes one statement per receiving socket.
It can now fetch up to 32 KiB of markup per socket and verify signatures
for mention alerts. Build time, archive size and allocations are unmeasured.

## Composing, editing and deleting

Compare Campfire’s `composer_controller.js`, `messages_controller.js` and `form_controller.js` with Grail’s [editor](web/assets/editor.js) and [composer](web/assets/composer.js). The desktop quick reply and expanded editor use the same form validation, upload and delivery path. Up opens the author’s last visible edit link from an empty live composer. The server checks access again. Grail navigates to a separate edit page where upstream edits inline.
The [shared editor](web/templates/_editor.html.grail) contributes its scripts
to the document footer on both full pages. The [same form](web/templates/_edit_frame.html.grail) is available as a fragment
when the Turbo-Frame header matches the upstream edit_message_ID convention.
Invalid updates require the same room and edit permissions as opening the
editor. They redisplay submitted markup as escaped text. Reattach files
after a validation failure. A plain textarea and submit button still work without JavaScript.

The [Chrome scenario](testdata/composer.mjs) follows an administrator and a second member through quick replies, formatting, multiline search, edit cancellation, saving and confirmed deletion. It also exercises touch input and guards against sending during IME selection. Chrome can serialize two visible lines as `One<div>Two</div>`. Both Rails’ `actiontext/lib/action_text/plain_text_conversion.rb` and Grail then produce `OneTwo`. The editor groups bare lines alongside their block siblings at submission so each line remains searchable after reload.

Upstream `test/system/composer_test.rb` and `test/system/sending_messages_test.rb` passed together with 23 tests, 198 assertions and no skips on seed 20303. The first combined run had two sign-in failures and a missing mention. All three passed unchanged on retry before the full rerun. The Grail scenarios cover a subset of these behaviors.

### Clipboard and edit round trips

The table paste and formatted Trix edit cases in upstream `test/system/composer_test.rb` passed together in Chrome with 23 assertions and no skips. [Grail’s Chrome scenario](testdata/paste.mjs) uses the same dual-format clipboard event as `test/test_helpers/rich_text_editor_helper.rb`. It sends a table, edits it with formatted text, checks the other member’s view after reload and verifies that saving again keeps the same rendered markup.

The [editor](web/assets/editor.js) parses pasted HTML in an inert template and rebuilds formatting before insertion. It drops remote images and styles. The browser test checks requests, link filtering, literal text fallback, selection and undo. The server still filters every submitted message independently. The browser only attempts rich paste for HTML up to 32 KiB and 100 levels deep. A clipboard with no usable formatting can supply plain text. Draft storage remains text only.

Grail extends the upstream formatted edit case with a leading blank line
inside a code block. HTML parsing consumes the first newline after
`<pre>`. The editor serializes a disposable copy with an extra newline
when needed. The server does the same after filtering so a second parse
on display preserves the author's text.

### Message input

The upstream MessagesController permits a body, attachment and client
message ID. Rails' ActionDispatch::ParamBuilder keeps the last repeated
scalar. Grail also accepts a format and a removal checkbox. Each scalar
can occur at most once in the submitted form and cannot be a file.
Go parses files and text into separate maps, so [binding](web/files.go)
checks both. Ambiguous fields return 400 on create and edit. An ordinary
invalid body still gets 422 with the submitted text on edit.

### File uploads

[Single-file fields](web/files.go) count both multipart text and file
parts under the submitted name. An unselected control sends one blank
text part. A named file can contain zero bytes. Reject repeated or mixed
parts before saving. Avatars share the 6 MiB request ceiling, emoji have
a 128 KiB file limit and message attachments have a 5 MiB file limit.
The profile form never fills password or file fields on redisplay.

Campfire’s `composer_controller.js`, `drop_target_controller.js` and `models/file_uploader.js` collect selected files, sort by name and send each with its own client ID. All five upstream `test/system/uploading_files_test.rb` cases passed in Chrome with 31 assertions and no skips. Grail uses the existing live outbox and one authorized multipart POST per message. Each successful file has its own transaction, with no schema change. A single file retains Grail’s caption support. Multiple files leave text for a separate message. The plain form, edit screen and historical timelines still submit one file at a time.

After form parsing and CSRF validation each handler instance admits two simultaneous requests containing files. Avatars, emoji and message uploads share these slots. A third receives 503 with Retry-After before reaching the controller. Text-only multipart posts can still proceed. The 6 MiB request limit applies before admission. Message bodies have a separate 32 KiB limit before HTML parsing and files have a 5 MiB limit. Downloads and direct Go callers bypass upload admission.

The [slot test](web/uploads_test.go) checks saturation and retry. Two slots let one upload proceed while another is busy. For sizing, two single-iteration measurements on Go 1.27.3 darwin/arm64 used a 4000×4000 solid-color progressive 4:4:4 JPEG (188 KB) and a 4000×2000 16-bit RGBA gradient PNG (72 KB). Total allocations per avatar fell from 295 MB to 242 MB and from 130 MB to 66 MB respectively. Message previews allocated 244 MB and 68 MB. Two simultaneous JPEG previews can therefore allocate about 488 MB before other request costs. These totals include decoder scratch space and do not measure peak live memory. The slot limit bounds active handlers only.

[Chrome](testdata/uploads.mjs) drops files alongside a picker selection, removes one, refuses the first request and downloads the other two from a second session. It restores only the rejected file, checks the 5 MiB limit without posting an oversized file and verifies that a full draft stays put when it cannot fit in the outbox. Network errors and redirects use intercepted requests. The [clipboard scenario](testdata/paste.mjs) checks repeated file pastes. File-only failures stay local to their card. Room and session revocations can still close the live page. Upload progress, local image previews and multi-file sends outside live timelines remain open.

### Permalink snapshots

Upstream `Message::Pagination.page_around` combines two pages and an
anchor. Its timestamp-only predicates omit peers tied with the anchor.
Grail orders by creation time and ID. The [Active Record comparison](testdata/permalink.rb)
takes an offset into that complete order and preloads under strict loading.
[History tests](web/history_test.go) check the IDs, creators, boosts and
boosters, including multiple children on both page boundaries.

Deleting the anchor on a second connection before the first neighbor
query used to return the anchor without either of its two boosts. Both
boosts disappeared in the same transaction as their parent. [MessagesAround](chat/message.go)
now reads that graph in a read-only repeatable-read transaction. The
next lookup sees the deletion. Room navigation, inline references and
later downloads have independent authorization and snapshot boundaries.

An 81-message window uses five reads plus one if boosts need authors.
BEGIN and COMMIT add two statements. Three local runs of 200 unboosted
windows with `BenchmarkRoomHistory/Anchor` on Go 1.27.3, M5 Pro, six
processors gave medians of 500 → 498 µs, 251,251 → 251,708 bytes and
1,546 → 1,560 allocations. Timings overlap and exclude network latency
to a remote database. Campfire gained eight net production lines. No
framework API, concept or generated source changed. Build cost was unmeasured.

### Message boosts

Compare Campfire’s `app/models/boost.rb`, `Messages::BoostsController` and Rails’ `associations/builder/belongs_to.rb`. The upstream boost controller, boosting and message menu tests passed together in Chrome and Rails on seed 3583 with 13 tests, 147 assertions and no skips.

[Boost writes](chat/boost.go) lock the room and check membership and message ownership by the room. Only the booster can delete a boost. A foreign key cascades message deletion. Grail enforces the upstream form’s required text and 16-character limit on the server, counting Unicode code points. The [nested endpoints](web/messages.go) return 204 on success. The room renders the form locally. A deferred message touch publishes a replacement card via the existing database trigger. [Transaction tests](boosts_test.go) check rollback and coalescing across savepoints. Replacing the card sends more bytes than Rails’ targeted append or remove, but keeps one rendering path and one retained event format.

[History](web/history_test.go) and [stream fan-out](web/message_stream_test.go) each spend one additional query on boosts and one on boosters when present. The preload spans both sides of an anchor and the renderer shares the HTML across viewers. Boosts sort by creation time, then ID.

[Two Chrome sessions](testdata/boosts.mjs) check the eight reaction controls, send a thumbs up and a text boost, verify the author’s delete control, remove a boost and reload. A local boost draft survives another viewer’s reaction, a message edit and a timeline refresh while the message stays visible. Drafts do not survive navigation. Bot endpoints and standalone boost frames remain open.

### Message actions

Upstream `test/system/message_menu_test.rb` passed in Chrome on seed 3583 with 4 tests, 26 assertions and no skips. See `messages_controller.js`, `copy_to_clipboard_controller.js` and `messages/_actions_menu.html.erb` in Campfire.

Grail renders one [template](web/templates/room.html.grail) per room. [The timeline](web/assets/messages.js) fills a native disclosure on first use, including for attachments. The card supplies the permalink, download and permitted edit link. A streamed replacement starts fresh. The server still authorizes each request. Search results and the standalone message page have no menu. The standalone page keeps the direct Edit link for authorized viewers, as does the room without JavaScript.

[Two Chrome sessions](testdata/live.mjs) check author and reader controls on a streamed message. [Reply and copy tests](testdata/reply.mjs) cover reopening, Escape and focus, exclusive disclosure, attachment downloads and the absence of menus outside a room. The browser intercepts clipboard writes to check the exact URL and simulate denied access. Picture sharing is available through the preview.

### Quoted replies

Campfire’s `reply_controller.js` copies the displayed message into a blockquote, adds the author and a permalink, and puts the caret after the citation. The two reply cases in `test/system/composer_test.rb` and the attachment case in `test/system/message_menu_test.rb` passed together in upstream Chrome with 22 assertions and no skips.

The [Grail Chrome scenario](testdata/reply.mjs) quotes a streamed card, sends the reply, reloads it, follows its link and quotes it again. It checks formatting, literal mention text, signed file replies and draft replacement. Upstream Campfire offers Download alone for files. Grail also offers Reply to exercise [Action Text file references](../../COVERAGE.md#quoted-files) in a real room. Grail asks before overwriting a nonempty draft. The citation is editable message content. It carries no authority about who wrote the original. The permalink goes through ordinary room authorization. Grail strips mention classes during sanitization and has no embedded link previews to remove yet. The plain textarea fallback has no Reply control.

## Sending while another message is pending

Compare upstream `composer_controller.js` and `test/system/sending_messages_test.rb`. On signed live timelines, [the composer](web/assets/composer.js) snapshots each submission and gives it up to ten seconds before starting the next POST. Requests time out after thirty seconds. A slow first request can still commit second. The outbox holds up to eight pending or failed submissions, including their files, in the current page only.

[Chrome](testdata/sending.mjs) holds a POST open, sends another, checks literal text and ordering, and drops an acknowledgement after a real commit. A failed submission stays available for manual recovery. Restore requires an empty editor. Check the timeline before retrying because the original request may have committed. A 404 disables the composer. A broadcast or room refresh can confirm the submission even if the HTTP acknowledgement was lost.

### Message identity

Upstream `test/system/message_id_spoofing_test.rb` and `test/controllers/messages_controller_test.rb` passed 27 tests with 215 assertions and no skips. Campfire's `MessagesHelper` calls Rails' `ActionView::RecordIdentifier.dom_id`, which uses the record key. The [Grail article](web/templates/_article.html.grail) uses that key for both the article and the stream target. [HTTP tests](messages_test.go) cover two posts by one author with the same client ID, generated IDs on omission and preservation on edit. Grail accepts up to 255 bytes of valid UTF-8 without NULs. An invalid client ID on creation returns 422 before the write transaction.

Like upstream `messages_controller.js`, the browser matches a random client ID only against local pending messages. Grail also checks the author. The database primary key identifies every persisted card, including when different authors supply the same client ID. [Chrome](testdata/reconcile.mjs) checks edits with shared and distinct client IDs, controls both arrival orders, deletes a message before its delayed POST returns, and checks the ten-second queue timeout with a suppressed broadcast. A stale response cannot restore a deleted card after the broadcast confirmed it. Client IDs do not provide idempotent writes.

### Drafts

Upstream saves drafts by room in local storage. On signed live timelines Grail saves only the unsent plain text in tab session storage, scoped by login and room. Opening a live timeline under a different login clears older scopes in that tab. Reloading loses rich formatting, attachments and the in-memory outbox. Draft storage is optional and does not encrypt local data.

## Reconnecting to a busy room

Upstream Campfire's `refresh_room_controller.js` submits the last update time and the IDs on screen. `Rooms::RefreshesController` sends changes and flags an incomplete page for the paginator. Grail uses [bounded server-rendered windows](web/assets/messages.js). A reader following live messages gets the latest 40. A reader scrolled back gets a window around the first visible message, with at most 40 neighbors on each side. If that message has disappeared, the permalink falls back to the live tail. The Latest messages link on an automatically anchored page returns to live updates without replacing the composer.

All three upstream `system/catching_up_after_a_dropped_connection_test.rb` cases passed in Rails (45 assertions). [The Chrome scenario](testdata/catchup.mjs) keeps HTTP available with both live transports down. A second author posts before two local sends. A live message then overtakes the reconnect response. The next window must include all five messages in order, once each, including the one already on screen.

Grail keeps unchanged cards mounted when windows overlap. The browser remembers the server markup before controls are added, plus the card's identity and ordering attributes. This costs one extra markup string per displayed message and no extra database queries. Comparing only message timestamps would miss changes to names, boosts and permissions. Changing the scroll anchor preserves the card. Chrome checks all 1,296 combinations of previous membership and incoming absence, reuse or edit for four ordered messages. Separate tests check that [audio position](testdata/audio.mjs) and [open pictures](testdata/sharing.mjs) survive a refresh.

Upstream `refresh_room_controller.js`, `composer_controller.js` and `test/system/reconnecting_test.rb` give disconnected rooms five seconds before disabling the composer. Grail uses one grace period across retries and keeps the draft mounted. Either a confirmed room subscription or a working EventSource restores the composer. If the first visible message disappeared during the outage, refresh tries one more visible neighbor before falling back to the tail.

Rails Action Cable's `connection.js` stops reconnecting on a permanent disconnect. Grail closes both transports and probes room access with a single HEAD request. A valid session stays on the disconnected page with its draft. A revoked session returns to sign-in. A temporary server disconnect starts the usual reconnect loop.

All three upstream reconnecting system tests passed in Rails (14 assertions).
As in Campfire, the first socket retry waits one to two seconds so clients
spread out after a server restart. Later attempts back off to 30 seconds.
Rails passes an online event to Action Cable’s visibility monitor. Grail
retries immediately if a reconnect is pending. Leaving the page cancels
the retry and closes the fallback. [The Chrome test](testdata/reconnect.mjs)
advances the browser clock through two disconnects, sends a message from
another session, restores the network with timers paused and checks for
duplicate connections and stale offline timers.

A tab returning after more than a minute refreshes its window, matching upstream's visibility threshold. Any deferred update also triggers a refresh, even after a brief switch. The browser test simulates visibility changes and advances the hidden timestamp while leaving heartbeat timers running. It does not simulate operating-system suspension.

[The Chrome scenario](testdata/live.mjs) disconnects both transports across more than a page of updates and checks scroll position, edits, deletion, an unsent draft and a subsequent live delivery. [The database test](web/history_test.go) checks equal timestamps and membership filtering. With a local PostgreSQL test URL, run `go test ./internal/campfirepg/web -run '^$' -bench BenchmarkRoomHistory -benchmem` from the repository root. One visit check makes one query. Without boosts the latest window uses three queries and the anchored window uses five, including creator loading. Add one query when the window includes boosts. These counts exclude navigation, session setup, templates and network fan-out. The reads use separate statements and can observe concurrent changes.

## Association write permissions

[Campfire's compile-time checks](campfire_test.go) require both membership paths to stay read-only so the generated paths cannot bypass room authorization. [SQLite inventory](../sqlite/associations_test.go) permits placement writes only from the product side. Both apps check generated code against the migrated catalog.

## Custom emoji

The five upstream [custom emoji suites](TESTS.md) passed together on seed 38871 with 30 tests, 140 assertions and no skips. The Go browser scenario covers all six upstream system workflows.

[Account management](emoji_test.go) checks normalized names, competing inserts, member and administrator permissions, upload limits, image delivery and removal. [Chrome](testdata/emoji.mjs) verifies that a duplicate name preserves the selected file and that a second submission succeeds. The account policy is checked again under a shared lock after decoding. The unique index decides concurrent name conflicts.

Grail stores the displayed image in PostgreSQL. The list projects only IDs, names and creator IDs. PNG and JPEG uploads become PNGs up to 128 pixels per side. GIF and decodable WebP uploads keep their bytes. The GIF decoder validates the first frame. Animated WebP is outside the current decoder’s capabilities. Both the upload and stored image must fit 128 KiB. The original Rails app keeps originals and variants in Active Storage.

[Shortcodes](web/shortcodes.go) follow Campfire’s `CustomEmojisHelper`. Message text and boosts use the current catalog at render time. Escaped text stays escaped and replacements skip attributes, code and preformatted text. Edits and quotes keep the shortcode. Removing an emoji restores the literal text on the next page load. Already delivered cards keep their image tags. Replaying a completed event reads the current catalog.

Messages and boosts enlarge emoji using the same plain text test as Campfire. Known shortcodes are removed before trimming outer ASCII whitespace. Internal spaces and zero-width joiners prevent enlargement. Shortcodes split across formatting can count for sizing even though image substitution works within individual text nodes. [Chrome](testdata/emoji.mjs) checks live and reloaded sizes. [Go tests](web/shortcodes_test.go) check every Unicode scalar against a digest of the 2,880 accepted by upstream Ruby 4.0.10. Run `ruby testdata/emoji_ranges.rb` here with the sibling once-campfire checkout to refresh the matcher when the reference changes.

[Rendering tests](web/message_stream_test.go) hold 32 overlapping loads at one lookup under virtual time. Separate PostgreSQL cases check that shortcodes cost one catalog query with one or forty boosts. Messages with no shortcode pay no catalog query. [Two browsers](testdata/emoji.mjs) check the author’s boost control, the other member’s live update and quoting.

[Autocomplete](web/assets/emoji-prompt.js) follows the upstream text prompt controller and the system tests for Lexxy. A single listbox serves the active composer, edit field or boost. The query escapes literal wildcards and ranks prefixes before substrings, then sorts by name and limits results to 20. The browser aborts stale queries and checks the selection again before insertion. A rich editor selection binds the [signed emoji ID](#signed-message-workflow). Boosts and manually typed shortcodes still follow the current name, so reusing a deleted name can change how those look.

## People and mentions

The Rails autocomplete controller and mentionee suites plus three composer scenarios (insert, edit and quote) passed together on seed 50469 with 10 tests, 63 assertions and no skips.

[Directory tests](directory_test.go) exercise HTML and JSON suggestions, signing, avatar retrieval, filtering and membership revocation. The candidate query includes active users and checks both memberships in the same statement when scoped to a room. Unfiltered pages use SQL limit and offset. For filtered pages, Go folds Unicode names while streaming IDs and names in database order. A sparse match can scan the entire eligible directory. Unlike the upstream SQL LIKE filter, percent and underscore are ordinary search characters.

The `sgid` field signs a Campfire user GlobalID with the configured link
verifier. Existing avatar links with the mention prefix remain readable.
Use the same persistent key on every replica. A standalone handler's random
key lasts only for its lifetime. The [Rails comparison](#inline-reference-trial)
uses the Rails attachable purpose explicitly.

## Campfire product backlog

The [framework roadmap](../../docs/roadmap.md) takes precedence. Pick a
scenario below when it exercises a missing framework behavior. Product
features such as Slack and Discord importers can wait once shared historical
writes and retries are verified.

1. **Live collaboration.** Compare mentions with the upstream system tests.
2. **Media and notifications.** Add video posters, voice notes, offline device subscriptions and provider delivery retries. Keep real outbound delivery disabled in tests.
3. **Search and integrations.** Compare stemming and mixed-language tokenization on larger histories. Separate link previews, bots and webhooks from ordinary browser requests.
4. **Imports and operational parity.** Translate Slack and Discord into shared historical writes. Enforce unique origin keys and safe retries across workers. Revisit caching, PWA behavior and deployment only after correctness comparisons.

## Message caching

The upstream `app/views/messages/_message.html.erb` and
`app/helpers/messages_helper.rb` include presentation versions and actual
record values because SQL edits can leave timestamps unchanged.
[Campfire's renderer](web/message_view.go) shares a 64 MiB process-local
LRU between sanitized text and rendered articles. Text uses one slot
per message ID, versioned by exact source markup. Articles use a digest
of all display values, including creator names, boosts and expanded emoji,
plus the template tree and an explicit helper revision. Bump that revision
when changing presentation logic. Old article versions, names and text can
remain in memory after edits or deletion until eviction or process exit.

Timelines, search results and Turbo Stream changes reuse viewer-independent
articles. An edit link or anchor bypasses article caching. Room membership,
edit permissions, CSRF tokens and streamed delivery checks stay outside
the cached template. The [measurements](../../docs/view-study.md#shared-message-fragments)
include both cold and warm costs.

The messages index authorizes the room and renders the current timeline before calculating an ETag over its bytes. Revalidation can save network traffic. It still runs the presentation queries and template. TestTimelineRevalidation covers a warm fragment across viewers, a creator rename and revoked membership. Full response caching and collection preloading on cache misses remain open.

## Signed message workflow

[Posting a reference](messages_test.go) starts with the directory's signed
user ID. The HTTP handler rejects repeated body fields. Post and ReviseMessage
verify the document before locking, then check the actor and room before
[resolving references](chat/inline.go) inside the write transaction.
A user must be active and belong to that room. Custom emoji are shared
across the account. The writer takes key-share locks in emoji ID order.
The saved markup preserves visible signatures without submitted labels
or presentation attributes. The search column uses # to separate words.
A stale edit replaces an unavailable reference with plain fallback text.

[Reading](web/inline.go) shares signature verification across a page and
queries all requested room and target pairs in one statement. The same
user can be visible in one hit and unavailable in another. The editor
receives fresh labels and authorized tokens. Readers receive escaped
names and trusted emoji images without signatures. Signed articles skip
the shared caches. Ordinary messages keep the existing cached path.

[Chromium](testdata/emoji.mjs) picks a room member with @ and an emoji
with a colon, then checks the two signed IDs on the edit page. The caret
must leave the non-editable mention so typing can continue. A second
session sees both the post and the edit, then reloads the saved message.
Quoting and tab drafts keep plain text. See [live alerts](#live-alerts) for delivery.

The picker adds 39 net application lines across Go, JavaScript and
templates. It reuses the two suggestion endpoints and adds no framework
or generated code. A selected emoji supplies its own ID for sizing,
without another catalog query. Picker build time, artifact size and
runtime allocations were not measured.

The earlier server integration added 248 net production Go lines in Campfire, 22 net
in Grail and no generated code. The public Document separates scanning,
reference collection, storage, display and editing. On Go 1.27.3 darwin/arm64,
three 100-iteration runs of BenchmarkMessageViews measured a median
807 allocations for a shared 40-message ordinary timeline and 46 for
an ordinary broadcast. These measure rendering only. Signed page allocations,
compile time and package size changes remain unmeasured.

## Inline reference trial

Rails checks noneditable Trix figures in
`actiontext/test/system/trix_editor_test.rb`. In the Grail trial,
Backspace after a mention used to change its label while leaving the
reference in place. The editor sets `contenteditable="false"` on each
reference at startup and removes that attribute from the submission
copy. Adding the attribute to the server's editor output instead caused
Action Text to preserve it in storage during the live comparison.

[The test](web/inline_test.go) stores a block with two mentions of
the same member and one custom emoji imported from a Trix figure
through User.Post. [Chromium](testdata/inline.mjs) edits the surrounding text in
the actual edit frame using editor.js. Backspace removes a repeated
mention as one unit and undo restores the signed IDs in order. A lone
mention survives submission without acquiring a block wrapper.
The test saves through User.ReviseMessage, reloads through User.MessageIn
and compares both body columns. The socket renderer replays one event
before and after revocation and verifies four queries each time, excluding
subscriber checks. The [HTTP test](messages_test.go) also posts a directory
token and resubmits a stale edit after membership removal.

[Action Text](testdata/inline.rb) resolves the same signed GlobalIDs,
strips editor children and converts a quotation with repeated slots
to plain text using Campfire's user and emoji labels. The comparison
runs the Rails Trix editor adapter in both directions. Grail reads the
signed figure identity and writes its own editor markup. The browser
uses Campfire's editor. Rails view partials and the Trix JavaScript
client remain outside this comparison. Grail additionally discards supplied captions,
content and URLs. A forged token or unavailable target becomes plain
`[unavailable]`. A remaining viewer sees the fallback after deletion of
the emoji and removal of the mentioned member. A viewer removed from the
room cannot reload or search for the message. The same signed references
in two rooms produce different visible labels and mentioned member IDs.

With resolved text stored in the body column, PostgreSQL search still
finds the message by the departed member's name and deleted emoji.
Replacing each signed slot with `#` in that column removes both
matches while preserving authored words and the signed HTML. This
was the original trial. The shipped writer uses the neutral index. See [D49](../../DECISIONS.md#d49-how-should-applications-resolve-inline-references).

Plain messages and invalid references need zero attachment queries.
Forty copies of the three-slot paragraph take one lookup and produce
one distinct mentioned member. The original trial shared the sanitizer with richtext
through an internal package, adding 50 net framework Go lines. No public
API, generated code or production application code changed. The two Go
archives together grew from 107,644 to 135,250 bytes compared with the
original single package at 02e9706. The Campfire binary grew by 192 bytes.
Three 200 ms BenchmarkParse runs on Apple M5 Pro retained 35 allocations
for replies and quotes and 2,181 for the list. These measure ordinary
rich text.

### Inline write timing

A temporary Go overlay at 3714289 passed a verifier into Post and
ReviseMessage. It scanned a signed mention before the transaction and
queried visible identifiers in the writing transaction. The message
contained only one slot with a forged caption. A visible slot stored
the signed ID without a label and indexed U+FFFC. A missing member
produced plain `[unavailable]` for both columns.

For each operation, lock the room and remove the mentioned member on
another connection. Wait for PostgreSQL to confirm the writer is blocked,
then commit or roll back. Also try removing the author, breaking the
lookup table, denying the writer permission with the table still broken,
and failing a later statement (unread enqueue or replacement file insert).
Check the original message, both body columns, file metadata, unread
markers and job count after each outcome.

Looking up IDs before taking the room lock failed four of twelve cases.
Both writes kept a revoked reference and both unauthorized attempts
reported the lookup error. All twelve passed with lookup after the
room lock and author checks, including message ownership for edits.
This assumes Read Committed and a roster change that locks the same
room. It says nothing about concurrent emoji deletion. The trial
used a single visibility query without measuring its plan.

The [permanent regressions](messages_test.go) check revocation of the
author and the mentioned member separately. TestInlineWriteLocks also
probes the referenced emoji with FOR UPDATE NOWAIT before the outer
transaction commits. Both create and edit exclude the competing lock
and allow removal after commit.

### Concurrent emoji removal

A second overlay at d7163ba used the private signed document in both
Post and ReviseMessage. A room lock protects membership changes, but
deleting a custom emoji takes no room lock. To test whether a reference
remains valid through the write, delete the emoji on a second connection
and lock the messages table in SHARE mode in that transaction. This lets
the editor read the message for update but blocks the eventual write.
Wait for PostgreSQL to report the blocker before committing or rolling
back the deletion.

With a plain lookup, post and edit both kept the signed slot after the
deletion committed. Adding `ORDER BY id FOR KEY SHARE` to the emoji
lookup made each writer wait at lookup. Both stored plain `[unavailable]`
on commit and retained the slot on rollback. All sixteen histories passed
three shuffled runs under the race detector. This tests deletion during
a write. Later removal still requires fresh visibility checks on reads.

The overlay added 68 application lines and one query for a body with
recognized IDs, combining room members and emoji. The Chromium editor,
Action Text comparison and local round trip passed three runs with these
operations replacing direct message writes. Searching for a name or
shortcode returned no match with U+FFFC in the index. Edited prose still
matched until viewer removal. The trial bypassed HTTP dispatch and did
not measure lock contention or prove index stability for arbitrary HTML.

### Inline lookup memory

An in-place Go 1.27.3 overlay at 6ff7465 split richbody.Parse just after
html.ParseFragment. Both variants walked the same sanitizer twice for
messages containing slots, verified each distinct token once per page
and reused the first output for ordinary messages. One reparsed the
source after lookup. The other held the parsed nodes for the second walk.
Slot order, HTML and plain text matched. Times include collection and
display, excluding SQL, article rendering and cache access.

| Page | Reparse / keep, µs | Allocated bytes | Allocations | Live bytes during lookup |
| --- | ---: | ---: | ---: | ---: |
| One paragraph | 9.0 / 5.9 | 21,902 / 14,363 | 174 / 118 | 910 / 2,013 |
| Four paragraphs and 36 ordinary messages | 65.7 / 52.9 | 280,264 / 251,050 | 1,490 / 1,263 | 5,595 / 11,015 |
| Forty paragraphs | 267 / 150 | 739,852 / 438,373 | 5,095 / 2,815 | 23,196 / 67,262 |
| Forty heavily formatted paragraphs | 2,051 / 1,366 | 3,556,913 / 1,942,797 | 46,463 / 23,504 | 22,848 / 1,260,066 |

Each paragraph contains Hello, a signed user, an emoji and the same user
again. The last workload appends 128 copies of `<b>x</b>` per message.
Each column gives medians of five runs in reparse / keep order. Timings
use 300 ms benchmarks. Live bytes estimate the post-GC heap increase
per page after collection, holding 4,000 messages across pages (800
for the formatted case) with the source strings already live. This
isolates additional retention during a wait. The formatted workload
is a sensitivity check, not an estimate of typical conversation traffic.

### Inline readers

An in-place Go 1.27.3 overlay at 39f9e89 compared three display paths.
All used the same Campfire resolver keyed by verified GlobalID. A callback
kept a token map in application code. Independent documents verified each
distinct token per message. A batch scan shared that map for the duration
of the scan and kept the verified IDs in slot order on each document.
Invalid slots kept their positions and rendered as unavailable. Ordinary
messages reused the first parse.

Under the race detector, all three matched the [existing trial](web/inline_test.go)
for HTML and text in two rooms with different memberships, including
tampered signatures. Each mixed page took one PostgreSQL query. An ordinary
message took zero. A direct single-document read also matched both rooms.

The table uses the first three workloads above, with the same two signed
tokens repeated across paragraphs. Each cell gives median µs, bytes and
allocations per page over five 300 ms runs. All paths use the page loop
even for one paragraph. Prebuilt labels replace SQL for timing.

| Paragraphs with slots / total | Callback | Independent documents | Batch scan |
| --- | ---: | ---: | ---: |
| 1 / 1 | 11.6, 21,943, 175 | 11.7, 22,235, 178 | 11.6, 22,231, 178 |
| 4 / 40 | 91.4, 283,650, 1,535 | 104.2, 301,689, 1,758 | 92.6, 289,611, 1,598 |
| 40 / 40 | 348.2, 744,879, 5,176 | 465.0, 895,442, 7,095 | 355.1, 765,103, 5,493 |

Excluding shared lookup, the callback needed 49 application lines.
Independent documents took 29 and a batch scan 25. A direct single read
took 11. The document trial added 71 framework lines for scanning and
display including both entry points. It generated no code and covered
only display. This trial measured neither build
cost nor an end-to-end timeline. A page of entirely distinct tokens
would remove the opportunity to share verification across messages.

### Signed document trial

[Campfire's comparison](web/inline_test.go) now passes the attachable
verifier's Verify method to [ScanMany](../../richtext/document.go).
Campfire resolves GlobalIDs in one query and supplies visible labels by
ID. The document keeps the original source and slot order together.
A repeated signature, valid or invalid, is checked once per scan.
Rejected slots have an empty ID. Even a label for that ID cannot
authorize them. A missing label renders the caller's escaped fallback
and drops the token. Stored markup omits labels, editor markup retains
authorized tokens and display emits only escaped text for each slot.
The application can supply different labels on the next render.

Against 9445d64, the internal implementation adds 99 net Go lines. The
Campfire test grew by three lines including the error checks for all
three outputs. Public APIs, generated code, production callers and query
counts are unchanged. Seven paired warm dependency compiles on macOS
arm64 with Go 1.27.3 and six compiler workers took median 22.79 ms before
and 24.34 ms after for internal/richbody. The one-minute load average
after the runs was 4.79. The internal package archive grew from 128,130
to 216,328 bytes. The public richtext archive went from 12,992 to 12,872
bytes. The internal cost is shared across models.

An overlay repeated the reader comparison above with the original
callback and the current document implementation. Median of five 300 ms
runs, excluding SQL, in µs, bytes and allocations per page.

| Paragraphs with slots / total | Callback | Batch documents |
| --- | ---: | ---: |
| 1 / 1 | 8.92, 21,819, 175 | 9.04, 22,060, 178 |
| 4 / 40 | 65.7, 282,794, 1,533 | 65.3, 285,460, 1,551 |
| 40 / 40 | 267, 743,235, 5,174 | 269, 758,931, 5,373 |

The document isolates token handling but adds allocations and has yet to
remove application code across a full write and read. Keep it internal
until the application exercises both display paths in [D49](../../DECISIONS.md#d49-how-should-applications-resolve-inline-references).

### Search text after filtering

The writer overlay indexed `Hello` for `Hel` followed by a newline,
a script element and `lo` before a signed slot. Action Text trims trailing
newlines on each text node. Removing the script joins the two nodes, so
reopening the saved HTML produced two words. [Parse and Stored](../../richtext/content.go) now derive text from
stable markup. [Rich posts](chat/attachment.go) need no extra parse in
application code. The [round trip](../../richtext/document_test.go)
also covers a revoked slot whose replacement needs escaping. This tests specific
word boundaries. It does not establish stability for arbitrary HTML.

The [Campfire trial](web/inline_test.go) originally supplied U+FFFC
for each retained slot. Under PostgreSQL's C locale, a mention between
`Edited` and `today` produced a single search term containing U+FFFC.
Searching for both words missed the message. The trial now uses `#`
because the [search column](db/migrate/20261213172000_search_message_words.sql)
splits ASCII punctuation before tokenization. After membership removal,
both words still match together and `Editedtoday` does not. A standalone
mention satisfies the nonblank body constraint and yields zero lexemes.
This choice affects the saved search column. Display and editor
labels still come from the current room lookup.

The original and revised writers both parse twice after lookup. A Go 1.27.3
overlay measured the two passes over one paragraph with one slot and
over twenty paragraphs each with a removed script and a slot. Across
five 300 ms runs, switching the second pass to saved markup took
allocations from 75 to 72 and from 1,142 to 941 respectively. The overlay
added no queries. Timings overlapped full verification.

### Replaying a mention

An in-place overlay at decc976 delivered one PostgreSQL replacement
event three times. Two subscribers stayed authorized throughout. The
first saw an escaped mention. After the mentioned member left, the
second should see a fallback. After the member rejoined with a new name,
the first should see the new label. Neither the message nor its event
position changed. The existing event key combines room and position.

| Overlay strategy | First delivery queries | Each replay | Result |
| --- | ---: | ---: | --- |
| Cache HTML with resolved labels | 5 | 1 | Both replays showed the old label |
| Reload the message and resolve outside the shared render | 5 | 5 | Both labels correct |
| Cache the card and signed source separately from display HTML | 5 | 2 | Both labels correct |
| Return a refresh signal | 4 | 1 | No article sent, requires a separate page read |

All three shuffled race runs agreed. Counts include the subscriber
check and exclude log reads and HTTP requests. The fixture has one
mention without boosts or shortcodes. The card variant serialized
display fields and signed source into a process-local cache. Each
delivery resolved visibility after leaving the shared render, then
rendered the article and checked the subscriber. This adds per-viewer
work. The trial did not measure concurrent fan-out, serialization cost
or changes between lookup and transmission.

### Concurrent mention delivery

The [renderer](web/message_stream.go) lets overlapping deliveries share
the initial message read. When a message has slots it removes that
room and position from the pending map before resolving them. Only
callers already waiting can share the result. Even a replay during
that lookup reads membership again. This works because inline labels
depend on the room. Any viewer-specific controls must stay outside the
shared article. Every delivery still checks the recipient's session,
user and original membership after rendering.

[BenchmarkMessageDelivery](web/message_stream_test.go) counted the
visits passed to PostgreSQL as well as statements. One broadcast to
128 viewers still checks 128 visits, grouped into queries of up to 64.
The table shows independent medians per event before and after closing
the group at lookup time. Go 1.27.3, six Go processors, M5 Pro,
PostgreSQL 18.7, three paired runs of 200 events alternating order
with the old renderer from `7180b39` via Go overlay.

| Mention viewers | Visibility queries | Visit queries | Total queries | µs | Bytes | Allocations |
| ---: | ---: | ---: | ---: | ---: | ---: | ---: |
| 1 | 1 → 1 | 1 → 1 | 5 → 5 | 200 → 195 | 44,594 → 43,728 | 511 → 504 |
| 32 | 32 → 1 | 24.70 → 18.86 | 59.70 → 22.86 | 642 → 434 | 943,198 → 87,933 | 10,848 → 1,316 |
| 128 | 128 → 1.03 | 99.98 → 31.75 | 231.3 → 35.87 | 2,176 → 501 | 3,749,079 → 168,458 | 43,198 → 2,181 |

Plain messages at 128 viewers took 433 → 451 µs and 36.63 → 35.83
queries. Arrival timing affects sharing. These runs exclude log reads,
WebSocket I/O, compilation and browser rendering. A late arrival can
start a second lookup. The three-second shared deadline now covers the
load and the slot lookup together. No article survives for a later replay.
