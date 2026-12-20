# Verification matrix

Use the [local tiers](CORRECTNESS.md#running-the-checks) to collect current evidence.
The Go workspace determines package and ordinary test membership.

| Evidence | Source | Failure condition |
| --- | --- | --- |
| Engine, transport, fault, crash, binary and model suites | [Package contracts](tools/testlog/contracts.txt) | A named test disappears, skips or passes fewer or more times than requested. |
| Engine parity | [Paired results](tools/testlog/parity.go) | A parent passes without exactly one passing PostgreSQL and SQLite branch per run. |
| Fuzzing | [Compiled targets](tools/testlog/fuzz.go) and package corpora | A target has no seeds or stops after replay. |
| Live comparisons | [References](tools/testlog/references.txt) | A required dependency goes unused. The cross marker selects the three-browser subset. |
| Layouts | [Field order](tools/testlog/layouts.txt) | A guarded declaration changes order. |
| Mutation controls | [Cases](tools/mutations/cases.json) | The baseline fails or the changed source fails without the expected assertion. |
| Function coverage | [Entrypoints](tools/crap/zero.txt) | A library function has zero coverage or any score exceeds 15. |

Run `go test -count=1 ./tools/testlog` to check declarations against the
workspace. Run `bin/verify report --zero-cov` to inspect measured gaps.
