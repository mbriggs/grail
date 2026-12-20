# Verification matrix

Counts cover tests declared in each public library package. The [required inventory](tools/testlog/required.txt) also checks examples, tools, the CLI and internal packages. Integration tests in other packages count under their owner. See [verification commands](CORRECTNESS.md) and [historical results](docs/archive/COVERAGE-HISTORY.md).

Refresh with `GRAIL_UPDATE_MATRIX=1 go test ./tools/testlog -run '^TestVerificationContracts$' -count=1`.

| Package | Required regressions | Fuzz targets |
|---|---:|---:|
| [actioncable](actioncable/) | 33 | 1 |
| [arel](arel/) | 30 | 1 |
| [cable](cable/) | 7 | 1 |
| [cache](cache/) | 20 | 3 |
| [calendar](calendar/) | 9 | 5 |
| [job/sqlite](job/sqlite/) | 88 | 0 |
| [job](job/) | 57 | 2 |
| [mailbox](mailbox/) | 29 | 3 |
| [mailer/deliveries](mailer/deliveries/) | 0 | 0 |
| [mailer/preview](mailer/preview/) | 3 | 0 |
| [mailer](mailer/) | 29 | 2 |
| [migrate](migrate/) | 14 | 4 |
| [model](model/) | 5 | 0 |
| [params](params/) | 12 | 1 |
| [publichttp](publichttp/) | 5 | 0 |
| [record/core](record/core/) | 1 | 0 |
| [record/sqlite](record/sqlite/) | 18 | 1 |
| [record](record/) | 20 | 0 |
| [recordgen](recordgen/) | 11 | 2 |
| [report](report/) | 3 | 0 |
| [richtext](richtext/) | 20 | 3 |
| [schema/sqlite](schema/sqlite/) | 3 | 1 |
| [schema](schema/) | 1 | 0 |
| [signed](signed/) | 1 | 3 |
| [storage/media](storage/media/) | 7 | 0 |
| [storage](storage/) | 15 | 2 |
| [testdb](testdb/) | 6 | 0 |
| [web/webtest](web/webtest/) | 4 | 0 |
| [web](web/) | 99 | 8 |
| [webpush](webpush/) | 13 | 0 |
