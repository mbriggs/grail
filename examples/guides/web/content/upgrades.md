# Rehearse a Grail upgrade

Keep a shop’s custom controller, check the generated records and make sure a new worker can still handle yesterday’s queue.

## Moving to the single records API {#records}

Remove the `compact` setting from each records package in `grail.json`.
Add `"associations": true` wherever you use generated associations or
preloads. Run `bin/grail db:generate` and review the diff. Programmatic
generators now call `recordgen.PostgreSQL.Generate` or
`recordgen.SQLite.Generate` with `recordgen.Options`. Use
`arel.Query(scope)` for select operations. Call `Preload` on the
collection itself. See [Stocktake](/guides/stocktake).

Use `web.App.Handler` for the browser stack or `web.FormProtection{MaxBytes: limit}.Handler(mux)`
for form processing alone. AVIF and HEIC workers need an ffprobe build
that supports tile grids.

Before switching traffic, check the formats your application uses.

- Encrypted cookies and flash values using nested metadata expire on the
  switch. Plan for users to sign in again. Replace SHA-1 key settings and
  reissue affected signed links.
- Start a fresh cache namespace for GE1 entries. Move encrypted cable
  subscriptions to a new topic if retained messages use plaintext or
  previous key identifiers. Drain old subscribers first.
- Before upgrading from a revision earlier than `c30ac588`, stop SQLite
  batch producers and let workers finish all batches and enqueue their
  callbacks. Verify that `SELECT count(*) FROM grail_jobs_batches WHERE finished_at IS NULL`
  returns zero. Older batches used zero to mean immediate delivery. Current
  workers interpret zero as January 1, 1970, inflating queue latency.
- Check queued payloads with custom JSON methods, fixed byte arrays or
  `omitempty` fields. Stored JSON now uses Go JSON v2 with deterministic
  map ordering, null collections and nanosecond durations. Finish any
  incompatible work before switching workers.
- Signed attachments remain usable. Unsigned archived cards no longer
  acquire a signature on read.

## Identify the version in use {#version}

From either [tutorial shop](/guides/shop), check where Go finds Grail.

```bash
go list -m github.com/mbriggs/grail
```

Look for `=>` and the directory of your checkout. The shop uses that source for both its imports and its local `bin/grail` tool. Changing the checkout changes both immediately. A version number to the left of the arrow cannot tell you which source you built. Record the checkout’s commit and any local changes.

Keep the working shop and its binaries available during the rehearsal. Use a separate working copy and a [restored SQLite](/guides/backup) or [restored PostgreSQL](/guides/postgres-restore) database. Point the rehearsal copy’s `go.mod` replacement at the candidate checkout. Run the same module check again. Make sure the original application still points at the previous source.

## Check a candidate {#candidate}

Review the changes to public packages and SQL migrations, and [what earlier applications have to do](https://github.com/mbriggs/grail/blob/main/docs/evolution.md). An application has its own copies of Grail's job migrations. Nothing reports one that you haven't copied yet, so run `bin/grail generate install job` first if the application has jobs, and review the files it adds. Then run these commands on the rehearsal database with the application’s CLI. On PostgreSQL keep a separate test database and update it too.

```bash
bin/grail db:migrate
bin/grail db:generate --check
if [ -n "$GRAIL_APP_TEST_URL" ]; then
    DATABASE_URL="$GRAIL_APP_TEST_URL" bin/grail db:migrate
fi
go test -count=1 ./...
```

Inspect the diff even when these commands pass. Development migrations can regenerate files. Review changes to keys, column types, association names and projections. Keep custom domain methods outside `records.gen.go`. The generated scaffold’s controllers, routes, forms, boot code and tests belong to the application. Compare a new scaffold in a scratch project if you want to adopt a changed convention. Replacing the existing files would lose local edits.

## Exercise old work {#work}

Before switching versions, queue a representative job and stop the old worker. With the candidate, deliver that job into an isolated capture destination. Check the arguments, recipient, message and final queue state. Never give a restored worker live delivery credentials.

Try editing a product created before the switch and opening an existing file. Build and start [both binaries](/guides/deployment) outside the rehearsal checkout. Check whether the previous binaries can still read the migrated schema and any new job arguments. If they cannot, plan an intermediate compatible change or a maintenance window. A code rollback alone cannot restore dropped data.

## When using a module proxy {#proxy}

Grail is pre-release. If your team distributes tagged builds through a private module proxy, use a shop without a local replacement. Update the Grail module with `go get github.com/mbriggs/grail@VERSION`, substituting the agreed version. Confirm the resolved version with the first command above. Follow the same database and worker checks before rollout.
