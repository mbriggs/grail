# Rehearse a Grail upgrade

Keep a shop’s custom controller, check the generated records and make sure a new worker can still handle yesterday’s queue.

## Identify the version in use {#version}

From either [tutorial shop](/guides/getting-started), check where Go finds Grail.

```bash
go list -m github.com/mbriggs/grail
```

Look for `=>` and the directory of your checkout. The shop uses that source for both its imports and its local `bin/grail` tool. Changing the checkout changes both immediately. A version number to the left of the arrow cannot tell you which source you built. Record the checkout’s commit and any local changes.

Keep the working shop and its binaries available during the rehearsal. Use a separate working copy and a [restored SQLite](/guides/backup) or [restored PostgreSQL](/guides/postgres-restore) database. Point the rehearsal copy’s `go.mod` replacement at the candidate checkout. Run the same module check again. Make sure the original application still points at the previous source.

## Check a candidate {#candidate}

Review the changes to public packages and SQL migrations. Run these commands on the rehearsal database with the application’s CLI. On PostgreSQL keep a separate test database and update it too.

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
