# Verification matrix

All 106 packages require direct tests under the race detector. The Tests column counts named [standalone checks](tools/testlog/required.txt). The Live column counts [external comparisons](tools/testlog/references.txt). A check marks a required suite in [contracts.txt](tools/testlog/contracts.txt). A dash means no suite is registered for that layer. PG and SQLite mark engine coverage independently. Parity requires a shared suite whose PostgreSQL and SQLite subtests both pass on each run. Crash marks a required test that restarts after abrupt process exit. Fuzz counts [targets](tools/testlog/fuzz.txt) with [reviewed seeds](tools/testlog/seeds.txt). The Controls column counts [negative controls](tools/mutations/cases.json) by the package changed. Zero counts [allowed uncovered entrypoints](tools/crap/zero.txt). Use `bin/verify report --zero-cov` for measured coverage.

See [verification commands](CORRECTNESS.md) and the [evidence and limitations](docs/archive/COVERAGE-HISTORY.md). Refresh with `GRAIL_UPDATE_MATRIX=1 go test ./tools/testlog -run '^TestVerificationContracts$' -count=1`.

| Package | Tests | Live | PG | SQLite | Parity | Fault | Crash | Transport | Binary | Fuzz | Leak | Model | Formal | Controls | Zero |
|---|---:|---:|---|---|---|---|---|---|---|---:|---|---|---|---:|---:|
| `actioncable` | 49 | 9 | — | — | — | ✓ | — | ✓ | — | 1 | ✓ | ✓ | ✓ | 2 | 0 |
| `arel` | 88 | 0 | ✓ | ✓ | — | — | — | — | — | 2 | — | ✓ | — | 1 | 0 |
| `cable` | 37 | 1 | ✓ | ✓ | ✓ | ✓ | — | — | — | 1 | ✓ | ✓ | ✓ | 0 | 0 |
| `cache` | 106 | 7 | ✓ | ✓ | ✓ | ✓ | — | — | — | 3 | ✓ | ✓ | ✓ | 1 | 0 |
| `cache/memory` | 2 | 0 | — | ✓ | — | ✓ | — | — | — | 0 | — | — | — | 1 | 0 |
| `calendar` | 32 | 8 | — | — | — | — | — | — | — | 5 | — | — | — | 0 | 0 |
| `job` | 290 | 15 | ✓ | ✓ | ✓ | ✓ | ✓ | — | — | 2 | ✓ | ✓ | ✓ | 3 | 0 |
| `job/sqlite` | 104 | 6 | — | ✓ | — | ✓ | — | — | — | 0 | — | ✓ | — | 0 | 0 |
| `mailbox` | 40 | 5 | ✓ | ✓ | ✓ | ✓ | — | ✓ | — | 3 | ✓ | — | — | 5 | 0 |
| `mailer` | 44 | 6 | — | — | — | ✓ | — | ✓ | — | 2 | ✓ | — | — | 0 | 0 |
| `mailer/deliveries` | 1 | 0 | ✓ | ✓ | ✓ | ✓ | — | — | — | 0 | — | — | — | 0 | 0 |
| `mailer/preview` | 6 | 2 | — | — | — | — | — | — | — | 0 | — | — | — | 0 | 0 |
| `migrate` | 60 | 0 | ✓ | ✓ | ✓ | ✓ | ✓ | — | ✓ | 4 | — | ✓ | — | 5 | 0 |
| `model` | 11 | 1 | — | — | — | — | — | — | — | 0 | — | — | — | 2 | 0 |
| `params` | 21 | 0 | — | — | — | — | — | — | — | 1 | — | — | — | 3 | 0 |
| `publichttp` | 16 | 0 | — | — | — | ✓ | — | ✓ | — | 1 | ✓ | — | — | 4 | 0 |
| `record` | 113 | 43 | ✓ | ✓ | ✓ | ✓ | — | — | — | 0 | ✓ | ✓ | — | 0 | 0 |
| `record/core` | 3 | 0 | — | — | — | ✓ | — | — | — | 0 | — | — | — | 3 | 0 |
| `record/sqlite` | 31 | 0 | — | ✓ | — | ✓ | — | — | — | 1 | ✓ | — | — | 1 | 0 |
| `recordgen` | 48 | 0 | ✓ | ✓ | — | — | — | — | — | 3 | — | ✓ | — | 0 | 0 |
| `report` | 9 | 1 | — | — | — | — | — | — | — | 0 | — | — | — | 0 | 0 |
| `richtext` | 32 | 3 | — | — | — | — | — | — | — | 3 | — | — | — | 1 | 0 |
| `schema` | 3 | 0 | ✓ | ✓ | ✓ | ✓ | — | — | — | 0 | — | — | — | 0 | 0 |
| `schema/sqlite` | 6 | 0 | — | ✓ | — | — | — | — | — | 1 | — | — | — | 0 | 0 |
| `signed` | 13 | 4 | — | — | — | — | — | — | — | 3 | — | — | — | 2 | 0 |
| `storage` | 35 | 1 | — | — | — | ✓ | ✓ | — | — | 2 | — | — | — | 1 | 0 |
| `storage/media` | 11 | 0 | — | — | — | — | — | — | ✓ | 0 | — | — | — | 0 | 0 |
| `testdb` | 9 | 0 | ✓ | ✓ | — | — | — | — | — | 0 | — | — | — | 1 | 0 |
| `web` | 209 | 25 | — | — | — | ✓ | — | ✓ | — | 8 | ✓ | — | — | 9 | 0 |
| `web/webtest` | 10 | 0 | — | — | — | — | — | — | — | 0 | — | — | — | 0 | 0 |
| `webpush` | 17 | 0 | — | — | — | ✓ | — | ✓ | — | 1 | ✓ | — | — | 4 | 0 |

<details>
<summary>Commands, examples, internal packages and tools</summary>

| Package | Tests | Live | PG | SQLite | Parity | Fault | Crash | Transport | Binary | Fuzz | Leak | Model | Formal | Controls | Zero |
|---|---:|---:|---|---|---|---|---|---|---|---:|---|---|---|---:|---:|
| `cmd/grail` | 90 | 9 | ✓ | — | — | — | — | — | — | 1 | ✓ | — | — | 1 | 0 |
| `examples/campfire` | 5 | 0 | — | — | — | — | — | — | — | 0 | ✓ | — | — | 0 | 1 |
| `examples/campfire/accounts` | 37 | 0 | — | — | — | — | — | — | — | 0 | — | — | — | 0 | 0 |
| `examples/campfire/chat` | 128 | 1 | — | — | — | ✓ | ✓ | — | — | 0 | ✓ | ✓ | — | 1 | 0 |
| `examples/campfire/cmd/demo` | 2 | 0 | — | — | — | — | — | — | — | 0 | — | — | — | 0 | 1 |
| `examples/campfire/cmd/generate-secrets` | 1 | 0 | — | — | — | — | — | — | — | 0 | — | — | — | 0 | 1 |
| `examples/campfire/cmd/mailers` | 1 | 0 | — | — | — | — | — | — | — | 0 | — | — | — | 0 | 1 |
| `examples/campfire/cmd/reindex` | 1 | 0 | — | — | — | — | — | — | — | 0 | — | — | — | 0 | 0 |
| `examples/campfire/cmd/repair-previews` | 1 | 0 | — | — | — | — | — | — | — | 0 | — | — | — | 0 | 0 |
| `examples/campfire/cmd/reset-password` | 1 | 0 | — | — | — | — | — | — | — | 0 | — | — | — | 0 | 0 |
| `examples/campfire/cmd/worker` | 9 | 1 | — | — | — | — | — | — | — | 0 | — | — | — | 0 | 0 |
| `examples/campfire/db` | 1 | 0 | — | — | — | — | — | — | — | 0 | — | — | — | 0 | 0 |
| `examples/campfire/imports` | 14 | 0 | — | — | — | — | — | — | — | 1 | — | — | — | 1 | 0 |
| `examples/campfire/internal/boot` | 4 | 0 | — | — | — | — | — | — | — | 0 | — | — | — | 0 | 0 |
| `examples/campfire/internal/paths` | 1 | 0 | — | — | — | — | — | — | — | 0 | — | — | — | 0 | 0 |
| `examples/campfire/internal/rendercache` | 1 | 0 | — | — | — | — | — | — | — | 0 | — | — | — | 0 | 0 |
| `examples/campfire/internal/settings` | 1 | 0 | — | — | — | — | — | — | — | 0 | — | — | — | 0 | 0 |
| `examples/campfire/internal/testapp` | 1 | 0 | — | ✓ | — | — | — | — | — | 0 | — | — | — | 0 | 0 |
| `examples/campfire/internal/webp` | 1 | 0 | — | — | — | — | — | — | — | 0 | — | — | — | 0 | 0 |
| `examples/campfire/opengraph` | 13 | 0 | — | — | — | — | — | — | — | 1 | — | — | — | 0 | 0 |
| `examples/campfire/web` | 128 | 55 | — | — | — | — | ✓ | — | — | 0 | — | — | — | 0 | 0 |
| `examples/campfire/web/channels` | 1 | 0 | — | — | — | — | — | — | — | 0 | — | — | — | 0 | 0 |
| `examples/campfire/web/controllers` | 3 | 0 | — | — | — | — | — | — | — | 0 | — | — | — | 1 | 0 |
| `examples/campfire/web/controllers/account` | 1 | 0 | — | — | — | — | — | — | — | 0 | — | — | — | 0 | 0 |
| `examples/campfire/web/controllers/authentication` | 2 | 0 | — | — | — | — | — | — | — | 0 | — | — | — | 0 | 0 |
| `examples/campfire/web/controllers/autocomplete` | 1 | 0 | — | — | — | — | — | — | — | 0 | — | — | — | 0 | 0 |
| `examples/campfire/web/controllers/bots` | 1 | 0 | — | — | — | — | — | — | — | 0 | — | — | — | 0 | 0 |
| `examples/campfire/web/controllers/messages` | 5 | 0 | — | — | — | — | — | — | — | 0 | — | — | — | 0 | 0 |
| `examples/campfire/web/controllers/rooms` | 1 | 0 | — | — | — | — | — | — | — | 0 | — | — | — | 0 | 0 |
| `examples/campfire/web/controllers/users` | 3 | 0 | — | — | — | — | — | — | — | 0 | — | — | — | 0 | 0 |
| `examples/campfire/web/helpers` | 1 | 0 | — | — | — | — | — | — | — | 0 | — | — | — | 0 | 0 |
| `examples/campfire/web/internal/controllertest` | 1 | 0 | — | — | — | — | — | — | — | 0 | — | — | — | 0 | 0 |
| `examples/guides` | 1 | 0 | — | — | — | — | — | — | — | 0 | — | — | — | 0 | 0 |
| `examples/guides/web` | 5 | 2 | — | — | — | — | — | — | — | 0 | — | — | — | 0 | 0 |
| `examples/sqlite` | 158 | 21 | — | — | — | — | ✓ | — | — | 1 | — | — | — | 1 | 0 |
| `examples/sqlite/inventory` | 1 | 0 | — | — | — | — | — | — | — | 0 | — | — | — | 0 | 0 |
| `examples/store` | 82 | 3 | — | — | — | — | — | — | — | 0 | — | — | — | 0 | 1 |
| `examples/store/cmd/mailers` | 1 | 0 | — | — | — | — | — | — | — | 0 | — | — | — | 0 | 1 |
| `examples/store/inventory` | 23 | 2 | — | — | — | — | — | — | — | 0 | — | — | — | 0 | 0 |
| `examples/store/locale` | 1 | 1 | — | — | — | — | — | — | — | 0 | — | — | — | 0 | 0 |
| `examples/store/web` | 2 | 0 | — | — | — | — | — | — | — | 0 | — | — | — | 0 | 0 |
| `examples/store/web/controllers` | 8 | 1 | — | — | — | — | — | — | — | 0 | — | — | — | 0 | 0 |
| `internal/catalogsql` | 1 | 0 | — | — | — | — | — | — | — | 0 | — | — | — | 0 | 0 |
| `internal/errtree` | 4 | 0 | — | — | — | — | — | — | — | 1 | — | — | — | 3 | 0 |
| `internal/fault` | 2 | 0 | — | — | — | ✓ | — | ✓ | — | 0 | ✓ | — | — | 0 | 0 |
| `internal/formkey` | 2 | 0 | — | — | — | — | — | — | — | 1 | — | — | — | 0 | 0 |
| `internal/formvalue` | 1 | 0 | — | — | — | — | — | — | — | 0 | — | — | — | 0 | 0 |
| `internal/forwarded` | 1 | 0 | — | — | — | — | — | — | — | 1 | — | — | — | 0 | 0 |
| `internal/jobrun` | 2 | 0 | — | — | — | — | — | — | — | 0 | ✓ | — | — | 1 | 0 |
| `internal/keycmp` | 3 | 0 | — | — | — | — | — | — | — | 1 | — | — | — | 0 | 0 |
| `internal/keyring` | 2 | 0 | — | — | — | — | — | — | — | 1 | — | — | — | 0 | 0 |
| `internal/lint` | 1 | 0 | — | — | — | — | — | — | — | 0 | — | — | — | 0 | 0 |
| `internal/localpath` | 2 | 0 | — | — | — | — | — | — | — | 1 | — | — | — | 0 | 0 |
| `internal/mailid` | 1 | 0 | — | — | — | — | — | — | — | 1 | — | — | — | 2 | 0 |
| `internal/naming` | 1 | 0 | — | — | — | — | — | — | — | 0 | — | — | — | 2 | 0 |
| `internal/querydescribe` | 1 | 0 | — | ✓ | — | — | — | — | — | 0 | — | — | — | 0 | 0 |
| `internal/requestid` | 1 | 0 | — | — | — | — | — | — | — | 0 | — | — | — | 1 | 0 |
| `internal/sim` | 1 | 0 | — | — | — | — | — | — | — | 0 | — | ✓ | — | 4 | 0 |
| `internal/sourcefile` | 3 | 0 | — | — | — | ✓ | ✓ | — | — | 0 | — | — | — | 0 | 0 |
| `internal/sqlitefile` | 2 | 0 | — | — | — | — | — | — | — | 0 | — | — | — | 0 | 0 |
| `internal/sqlitejob` | 15 | 0 | — | ✓ | — | ✓ | — | — | — | 0 | — | — | ✓ | 0 | 0 |
| `internal/sqlrow` | 3 | 0 | — | ✓ | — | ✓ | — | — | — | 0 | — | — | — | 1 | 0 |
| `internal/testcases` | 10 | 0 | — | — | — | — | — | — | — | 0 | — | — | — | 5 | 0 |
| `internal/testdb` | 13 | 0 | ✓ | ✓ | ✓ | ✓ | — | — | — | 0 | — | — | — | 2 | 0 |
| `internal/view` | 50 | 5 | — | — | — | — | — | — | — | 4 | — | — | — | 2 | 0 |
| `internal/wirejson` | 1 | 0 | — | — | — | — | — | — | — | 0 | — | — | — | 0 | 0 |
| `record/internal/assoc` | 5 | 0 | — | — | — | — | — | — | — | 0 | — | — | — | 0 | 0 |
| `record/internal/batch` | 7 | 0 | — | — | — | — | — | — | — | 0 | — | — | — | 0 | 0 |
| `record/internal/collection` | 2 | 0 | ✓ | ✓ | — | ✓ | — | — | — | 0 | — | — | — | 0 | 0 |
| `record/internal/finder` | 3 | 0 | — | — | — | — | — | — | — | 0 | — | — | — | 0 | 0 |
| `record/internal/identity` | 1 | 0 | — | — | — | — | — | — | — | 0 | — | — | — | 0 | 0 |
| `record/internal/txhooks` | 1 | 0 | — | — | — | — | — | — | — | 0 | — | — | — | 0 | 0 |
| `storage/internal/dimensions` | 1 | 0 | — | — | — | — | — | — | — | 0 | — | — | — | 0 | 0 |
| `tools/crap` | 14 | 0 | — | — | — | — | — | — | — | 0 | — | — | — | 3 | 1 |
| `tools/testlog` | 17 | 0 | — | — | — | — | — | — | — | 0 | — | — | — | 3 | 1 |

</details>
