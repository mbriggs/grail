# Campfire on SQLite

This is the fresh port of [Once Campfire](https://github.com/basecamp/once-campfire/tree/8a58768a38d3a6e77cdedcf4a0d39fef66e0fe93).
The [PostgreSQL port](../campfire/README.md) remains in verification during
the replacement. Start with an empty database from this directory.

```sh
bin/grail db:prepare
bin/grail db:generate --check
go test -race ./...
bin/grail server
```

Open http://127.0.0.1:3000/ and register the first administrator. Keep
the listener on loopback during setup. The first successful visitor owns
the account. Set GRAIL_SQLITE_PATH to choose another database.

The starting point was `grail new --sqlite`, `generate authentication` and
`generate install job`. The example joins Grail's Go module so the root
verification suite builds and runs it. Its launcher runs the local CLI.

## Coverage

Compare the upstream first-run controller and model tests with
[TestFirstRun](web/first_run_test.go) and [the setup race](domain/setup_test.go).
SQLite reserves the singleton account and inserts the user, optional
avatar, room, membership and session in one transaction. A failure at the
session insert leaves setup open. An encrypted, process-local flash cookie
carries errors across redirects. The avatar limit is 1 MiB and the stored
preview is PNG. The initial implementation uses generated sign-in and
reset conventions. The complete chat and administration workflows are
still in progress.

## Try live chat

Open the room in two tabs of the same browser. Send a message in one.
The other receives the sanitized article over Action Cable. The JavaScript
client is the upstream Rails bundle from Campfire's lockfile at
`439aad5ac9b0` ([license](ACTIONCABLE-LICENSE)). The page reloads the
latest 40 messages after subscription and merges concurrent appends by ID.

[The delivery test](web/messages_test.go) checks identical HTTP and
retained Turbo Stream payloads, rollback on broadcast failure, and loss
of membership between enqueue and delivery. A final socket write can
still race revocation. Stream names are scoped to one server process.
Restarting requires refreshing the page. There is no retention sweep yet.
