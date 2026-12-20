# Verification matrix

This table covers public library packages. Full verification also checks CLI, internal, tool and example packages. A check marks a required suite in [contracts.txt](tools/testlog/contracts.txt). A dash means no suite is registered for that layer. PG and SQLite mark engine coverage independently. Fuzz counts [targets](tools/testlog/fuzz.txt) with committed seeds. Zero counts reviewed [baseline entries](tools/crap/zero.txt). Use `bin/verify report --zero-cov` for measured coverage.

See [verification commands](CORRECTNESS.md) and the [evidence and limitations](docs/archive/COVERAGE-HISTORY.md). Refresh with `GRAIL_UPDATE_MATRIX=1 go test ./tools/testlog -run '^TestVerificationContracts$' -count=1`.

| Package | PG | SQLite | Fault | Transport | Binary | Fuzz | Leak | Model | Formal | Zero |
|---|---|---|---|---|---|---:|---|---|---|---:|
| `actioncable` | — | — | ✓ | ✓ | — | 1 | ✓ | — | ✓ | 0 |
| `arel` | ✓ | ✓ | — | — | — | 1 | — | — | — | 0 |
| `cable` | ✓ | ✓ | ✓ | — | — | 1 | ✓ | ✓ | — | 0 |
| `cache` | ✓ | ✓ | ✓ | — | — | 3 | ✓ | ✓ | — | 0 |
| `cache/memory` | — | ✓ | ✓ | — | — | 0 | — | — | — | 0 |
| `calendar` | — | — | — | — | — | 5 | — | — | — | 0 |
| `job` | ✓ | ✓ | ✓ | — | — | 2 | ✓ | ✓ | — | 0 |
| `job/sqlite` | — | ✓ | — | — | — | 0 | — | — | — | 0 |
| `mailbox` | ✓ | ✓ | ✓ | ✓ | — | 3 | ✓ | — | — | 0 |
| `mailer` | — | — | — | ✓ | — | 2 | ✓ | — | — | 0 |
| `mailer/deliveries` | ✓ | ✓ | ✓ | — | — | 0 | — | — | — | 0 |
| `mailer/preview` | — | — | — | — | — | 0 | — | — | — | 0 |
| `migrate` | ✓ | ✓ | ✓ | — | ✓ | 4 | — | — | — | 0 |
| `model` | — | — | — | — | — | 0 | — | — | — | 0 |
| `params` | — | — | — | — | — | 1 | — | — | — | 0 |
| `publichttp` | — | — | ✓ | ✓ | — | 1 | ✓ | — | — | 0 |
| `record` | ✓ | ✓ | ✓ | — | — | 0 | — | ✓ | — | 0 |
| `record/core` | — | — | ✓ | — | — | 0 | — | — | — | 0 |
| `record/sqlite` | — | ✓ | ✓ | — | — | 1 | ✓ | — | — | 0 |
| `recordgen` | — | — | — | — | — | 2 | — | — | — | 0 |
| `report` | — | — | — | — | — | 0 | — | — | — | 0 |
| `richtext` | — | — | — | — | — | 3 | — | — | — | 0 |
| `schema` | ✓ | ✓ | ✓ | — | — | 0 | — | — | — | 0 |
| `schema/sqlite` | — | ✓ | — | — | — | 1 | — | — | — | 0 |
| `signed` | — | — | — | — | — | 3 | — | — | — | 0 |
| `storage` | — | — | — | — | — | 2 | — | — | — | 0 |
| `storage/media` | — | — | — | — | ✓ | 0 | — | — | — | 0 |
| `testdb` | ✓ | ✓ | — | — | — | 0 | — | — | — | 0 |
| `web` | — | — | — | ✓ | — | 8 | ✓ | — | — | 0 |
| `web/webtest` | — | — | — | — | — | 0 | — | — | — | 0 |
| `webpush` | — | — | — | ✓ | — | 1 | ✓ | — | — | 0 |
