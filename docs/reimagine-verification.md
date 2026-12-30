# Reimagining verification

How would Grail check itself if we built that today? This covers `bin/verify`, the tools and
containers behind it, its gates, the lists they need, and the GitHub run. The features stay.
The tests of each package and `grail lint`, which applications use, are out of scope.

Status is open, agreed, kept or built. Sizes are lines of code, tests and lists.
Sizes and times after a change are estimates.

## What the history says

The timing history has 843 runs from 20 to 29 December 2026, 88 hours in all.

- One batch takes about an hour: `static`, `coverage`, `fast`, `full`, `guides`, then `deep` with 40 minutes.
  `full` repeats `static` and `coverage`.
- `deep` failed 29 times out of 39. 18 of those runs had no TLC file, and 14 failed for no other reason.
- Of the failures whose logs remain, these were defects that the everyday run on PostgreSQL 18 had missed:
  a deadlock in the OAuth cleanup (`246b23ee`), and a query that PostgreSQL 15 and 16 refuse
  (infinite timestamps, fixed before its commit). Both came from the PostgreSQL containers.
- Others came from OrbStack restarting, missing browser settings, or tests with short time limits on a busy machine.
- 90 of the 148 failure logs from the slow suites are gone, so older causes are unknown.
- GitHub's run failed on 10 of the last 11 finished pushes from 25 to 29 December. The logs show timeouts on its four-core
  machine and one stale control. Nobody followed it up.

## Large items

### 1. Two runs instead of 30 commands (open)

**Today:** `tools/verify` has 30 commands, 2,139 lines and 938 lines of tests. `release`, `cold`,
`compile-100` and `report` don't appear in the history, `discovery` and `schedules` ran on one day.
It also has a lock between runs, heartbeats, metrics, replay commands and its own history.

**Why:** it began as CI jobs, moved to this machine on 20 December, and grew a command per question.

**Simpler:** `bin/verify` before a commit and `bin/verify slow` before a release or after risky
changes to jobs, locking or the web server. Both take names to run one part. Check for Docker, the browser
and TLC at the start, not after 40 minutes. Keep the lock, the failure logs and the timing history.

**Size:** about 3,080 to 1,000. **Time per batch:** about 60 minutes to 15.

**Worse:** something only the slow run finds shows up days later, among more commits. No six-hour
discovery run, 100-table compile limit or cold download check, unless we put them in `slow`.

### 2. PostgreSQL 15 and 18 each time, 16 and 17 in the slow run (open)

**Today:** the tests of the database packages run on 15, 16, 17 and 18 in containers, two at a time,
with TLS, passwords, a pooler and real disk writes. About 20 minutes within `deep`.

**Why:** Grail supports all four. This suite found both defects above.

**Simpler:** the oldest version on every commit run, in the same container. The everyday run already uses 18.

**Size:** about the same. **Time:** 2 to 5 minutes for one version, beside other work.

**Worse:** a fault only in 16 or 17 waits for the slow run. The logs that remain show none.
The deadlock appeared on 17 by chance of timing, so fewer runs also find fewer races.

### 3. Endurance runs only in the slow run (open)

**Today:** Campfire and Stockroom serve requests for 15 minutes, once with the race detector and once
without, watching memory, open files and goroutines. 704 lines.

**Why:** a server that leaks slowly passes every short test.

**Simpler:** keep it as it is, in the slow run. One minute of it in the everyday run would catch a fast leak.

**Size:** about the same, less 60 lines of metrics for the discovery run. **Time:** 15 minutes less.

**Worse:** a slow leak is noticed later. The two variants failed once each in 44 runs, on the first day.

### 4. Fuzz what changed, and everything in the slow run (open)

**Today:** all 62 targets get 5 seconds in `full` and 3 minutes in `deep`, where that takes 22 minutes.
Extra code retries short runs, orders targets by saved inputs and proves that new inputs ran.

**Why:** parsers face hostile input. It found real faults: `FuzzLocalPath` on 25 December, and
earlier ones that left saved inputs.

**Simpler:** the everyday run fuzzes targets in packages that changed since the last push, for 20 seconds each.
Saved inputs always run, as ordinary tests. The slow run fuzzes everything for 3 minutes.

**Size:** about 250 to 80. **Time:** 3 minutes to under 1, and 22 fewer in `deep`.

**Worse:** a change in a shared helper doesn't fuzz the packages that use it until the slow run.
All 13 recorded failures came from `full` or `discovery`, none from `deep`.

### 5. Compare with Rails and browsers without repeating every test (open)

**Today:** `external` runs the whole test suite a second time, now with Rails, the Solid gems and Chromium present.
`browsers` then runs the marked browser tests in Chromium, Firefox and WebKit.

**Why:** tests skip when Rails or a browser is missing, so a run has to prove that none did.

**Simpler:** the everyday run has Rails and Chromium from the start, so each test runs once.
Firefox and WebKit go in the slow run.

**Size:** about 150 less. **Time:** most of 9 minutes, and 5 in `deep`.

**Worse:** the everyday run needs Ruby, the Rails checkout and a browser. A fault only in Firefox or WebKit waits.

### 6. Fail on any skipped test, and drop the lists (open)

**Today:** `tools/testlog` has 834 lines, 1,494 of tests and 331 of lists. The lists name about 120 tests that must
exist, by kind of evidence. They also hold minimum numbers of comparisons, field orders, and 205 old Campfire tests
with their successors.

**Why:** in December tests were moved and rewritten by the hundred, and one that vanished or skipped looked like a pass.

**Simpler:** the runner reads Go's test output, shows failures with their seed, and fails if anything skipped.
Keep the checks on the repository itself: documentation links, package map, imports and leak checks.

**Size:** 2,660 to about 700.

**Worse:** nothing complains when someone deletes or renames an important test. Only the diff shows it.
A test that loses its SQLite half goes unnoticed too.

### 7. A linter for complexity instead of our own coverage score (open)

**Today:** `tools/crap` (976 lines, 406 of tests) scores each function by complexity and coverage, limit 15.
A function that no test reaches fails too.

**Why:** the port of Campfire left long functions and untested ones.

**Simpler:** the complexity linter in golangci-lint with the same limit, and a small check on Go's coverage
file that lists functions no test reaches.

**Size:** 1,380 to about 100.

**Worse:** a function of complexity 14 with half its lines untested would pass. Today it fails.

### 8. No verification on GitHub (agreed)

**Today:** four jobs on every push. `coverage` takes 22 to 28 minutes on four cores, and its tests run out of time.
Red has become normal.

**Decided by Matt, 29 December:** verification runs locally, or across local machines. `.github/workflows/verify.yml` goes.
The workflow that publishes the guides stays.

**Open:** Matt has a Framework 13 and some older MacBooks. The Framework suits the slow run, which would leave the
Mac free. Its system, cores and memory aren't known yet. The MacBooks stay out unless one machine isn't enough.
The everyday run must never need a second machine, since a laptop can be asleep or away.

**Size:** 97 lines less.

**Worse:** nothing checks a clean checkout after a push. The local run has to notice a file that nobody committed.

## Small items

- **S1 (open)** Tests with limits under a second fail on a busy machine (`TestSidebarIdentity`,
  `TestSQLiteEncryption`, `TestSubscriptionLifetimes`, `TestSQLiteRecurringCoalescesDowntime`). Give them seconds, as `db607ee2` did.
- **S2 (open)** Stop building for Windows on each run. `e6096ef1` made it unsupported. Keep the 32-bit Linux build.
- **S3 (open)** Download TLC with its checksum when it's missing. Keep the seven models: they take 18 seconds.
- **S4 (open)** Keep the 67 planted mistakes in `tools/mutations/cases.json`, in the everyday run. They take 23 seconds.
- **S5 (open)** Move the compile limits and the binary size to the slow run. They take a minute.
- **S6 (open)** Keep the upgrade and SQLite driver checks in the everyday run. They take 7 seconds.
- **S7 (open)** Delete `docs/archive/COVERAGE-HISTORY.md`, 9,365 lines. Git keeps it.
- **S8 (open)** Fold `VERIFICATION_MATRIX.md` and the commands in `CORRECTNESS.md` into one short page. Keep the advice on writing tests.
- **S9 (open)** Shorten the runbook and the table in `AGENTS.md` to the two commands.

## Second pass

Nothing yet.
