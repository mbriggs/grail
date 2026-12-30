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

### 1. Two runs instead of 30 commands (built, `14d659ed`)

**Today:** `tools/verify` has 30 commands, 2,139 lines and 938 lines of tests. `release`, `cold`,
`compile-100` and `report` don't appear in the history, `discovery` and `schedules` ran on one day.
It also has a lock between runs, heartbeats, metrics, replay commands and its own history.
`external` runs the guides a second time.

**Why:** it began as CI jobs, moved to this machine on 20 December, and grew a command per question.

**Simpler:** `bin/verify` before each commit, on the Mac: lint, every test with the race detector on PostgreSQL 18 and SQLite,
and the second SQLite driver. It needs no Docker, Ruby, browser or network. It fails if a file isn't in Git.
`bin/verify slow` follows on the committed code, once per batch, on the Framework: guides, browsers, Rails, the PostgreSQL versions,
the upgrade check, endurance and fuzzing. Applications take a batch once it passes there. Both take names to run one part.
The slow run takes a longer time for fuzzing, endurance and schedules when asked, such as 30 minutes per target overnight.
That replaces `discovery`. Check for everything a run needs at its start. Keep the lock, the failure logs and the timing history.

**Size:** about 3,080 to 1,000. **Time before a commit:** about 60 minutes to 5. `full` takes under 4 today.
How long the slow run takes on the Framework is unknown.

**Worse:** a fault that only the slow run finds is already committed, and a later commit repairs it. No
100-table compile limit or cold download check.

**Agreed by Matt, 29 December:** commits may land on `main` before the slow run passes, as long as applications wait for it.

**Built:** the everyday run took 3:03 and 3:10 on the Mac, and the slow one 24 minutes without the PostgreSQL container.
Items 1 to 6, S5, S6 and S10 took 5,392 lines of runner, tests and lists down to about 2,500. Codex and Antigravity then looked for
ways to pass wrongly. They found that a run didn't notice the source changing, a fuzz target that tried nothing new, a named package
without tests, or a planted mistake that broke another test. All of these fail now.

**Decided while building:**

- The everyday run ignores files under `docs` that aren't in Git, since notes there break nothing.
- The slow run only takes a checkout without changes. Parts by name run on anything.
- `bin/verify ./job` runs the tests of a package with a database, in place of `fast`.
- `-times 30` makes fuzzing, endurance and schedules 30 times longer, with one number instead of three settings.
- The container only serves PostgreSQL. The tests run outside it, so it needs no Go, cache or copy of the runner. On the Mac, the
  database packages no longer run on Linux, and the endurance run no longer measures the memory of the whole process there. Both come back with the Framework.
- The slow run finds the tests that are gone by comparing with the last whole slow run that passed on the same machine.

### 2. Require PostgreSQL 18, and test it in a container in the slow run (built, `36902fec` and `14d659ed`)

**Today:** the tests of the database packages run on 15, 16, 17 and 18 in containers, two at a time,
with TLS, passwords, a pooler and real disk writes. About 20 minutes within `deep`.

**Why:** Grail supports all four. This suite found both defects above.

**Simpler:** Grail requires PostgreSQL 18. One container runs it on the Framework, with TLS, passwords, the pooler,
real disk writes and the 250 schedules, since the everyday run has none of these. The guides and packages state the requirement.
SQL written only for older versions can go.

**Size:** `linux.go` from 318 to about 150. **Time:** about 10 minutes instead of 20.

**Worse:** an application on 15 to 17 has to upgrade its database first. The deployed application uses 18.

**Agreed by Matt, 29 December.**

### 3. One endurance run, only in the slow run (built, `14d659ed`)

**Today:** Campfire and Stockroom serve requests for 15 minutes, once with the race detector and once
without, watching memory, open files and goroutines. 704 lines.

**Why:** a server that leaks slowly passes every short test.

**Simpler:** one run without the race detector in the slow run, for 15 minutes. The tests already look for races.

**Size:** about 60 lines less. **Time:** 15 minutes less on the Mac.

**Worse:** a race that needs minutes of load goes unseen. Antigravity would delete the harness.

**Agreed by Matt, 29 December.** The two variants failed once each in 44 runs, on the first day.

### 4. Fuzzing only in the slow run (built, `14d659ed`)

**Today:** all 62 targets get 5 seconds in `full` and 3 minutes in `deep`, where that takes 22 minutes.
Extra code retries short runs, orders targets by saved inputs and proves that new inputs ran.

**Why:** parsers face hostile input. It found real faults: `FuzzLocalPath` on 25 December, and
earlier ones that left saved inputs.

**Simpler:** the slow run fuzzes every target for one minute. Saved inputs always run, as ordinary tests.
Whoever changes a parser fuzzes it by name.

**Size:** about 250 to 60. **Time:** 3 minutes less before a commit. The two overlapped with other work.

**Worse:** a bad input turns up after the commit. All 13 recorded failures came from `full` or `discovery`, none from `deep`.

**Agreed by Matt, 29 December,** with item 1: one minute for each target, and longer when asked.

### 5. Compare with Rails and browsers without repeating every test (built, `300a02fa` and `14d659ed`)

**Today:** `external` runs the whole test suite a second time, now with Rails, the Solid gems and Chromium present,
and with it the guides. `browsers` then runs the marked browser tests in Chromium, Firefox and WebKit.

**Why:** tests skip when Rails or a browser is missing, so a run has to prove that none did.

**Simpler:** choose them by name: `TestBrowser...`, `TestRails...` and `TestSolid...`, which nearly all have already.
Before a commit, only tests with those names may skip. In the slow run, only those tests run, and none may skip.
All three engines stay. If WebKit doesn't run on the Framework, that part stays on the Mac.
Recorded Rails results are still compared before each commit.

**Size:** about 150 less. **Time:** most of 10 minutes, and the second run of the guides.

**So far:** every test that needs Rails, the Solid gems or a browser now has such a name, and one without it fails a check. A name that
starts with `TestBrowsers` runs in all three engines. The generated shop has a browser test of its own, `TestBrowserNewApp`. Measured on the
Mac on 29 December, all 253 passed: main packages 4:19 (the browser tutorial takes 3:53 of that), example apps 3:31, Firefox and WebKit
about a minute each per package. The commands that use the names come with item 1.

**Worse:** the ordinary tests run once per batch instead of several times, so a fault of timing has fewer chances to show.

**Agreed by Matt, 29 December.**

### 6. Fail on a skipped test, and report removed ones instead of keeping lists (built, `14d659ed`)

**Today:** `tools/testlog` has 834 lines, 1,494 of tests and 331 of lists. The lists name about 120 tests that must
exist, by kind of evidence. They also hold minimum numbers of comparisons, field orders, and 205 old Campfire tests
with their successors.

**Why:** in December tests were moved and rewritten by the hundred, and one that vanished or skipped looked like a pass.
The logs that remain show no missing test caught by a list. The main list doesn't mention OAuth.

**Simpler:** the runner reads Go's test output, shows failures with their seed, fails on a skip that the run doesn't expect,
and fails if a part ran no tests. It compares the code with the last batch that passed the slow run and prints each test that
was deleted or renamed. The report on a batch repeats them. Keep the checks on the repository itself: documentation links,
package map, imports, recorded Rails results, field orders and leak checks.

**Size:** 2,660 to about 900.

**Worse:** a missing test is reported, but doesn't stop the run. A test that loses its SQLite half goes unnoticed.

**From an application:** it would miss tests for jobs, OAuth and migrations. The printed list covers them.

**Agreed by Matt, 29 December.**

### 7. Keep CRAP, with a limit of 30 and less code (built, `a196aed3`)

**Today:** `tools/crap` (976 lines, 406 of tests) scores each function by complexity and coverage, limit 15.
A function that no test reaches fails too, unless a list excuses it.

**Why:** the port of Campfire left long functions and untested ones. In 44 of 57 saved failures only the score or that second
rule complained. With a limit of 30, one of the 44 fails: a generator with twelve functions that no test reached.

**Simpler:** the same score from the same test run, with the usual limit of 30. The second rule and its list go, and so do the
settings file, the allowlists, the report modes and running the tests itself. The message says what to do:
`chooseBase: complexity 12, 0% tested. Test at least 50% of it, or split it.`

**Size:** 1,386 to 223. A parser for coverage profiles came with a module we already use. A callback now counts toward the function around it.

**Worse:** an untested function passes up to a complexity of 5, and a fully tested one up to 30.

**Rejected:** separate limits for complexity and coverage. On the 80 saved entries they flag at least twice as many, and simple
untested functions again.

**Agreed by Matt, 29 December.**

### 8. No verification on GitHub (built, `c62d3fac`)

**Today:** four jobs on every push. `coverage` takes 22 to 28 minutes on four cores, and its tests run out of time.
Red has become normal.

**Decided by Matt, 29 December:** verification runs locally, or across local machines. `.github/workflows/verify.yml` goes.
The workflow that publishes the guides stays.

**Open:** Matt has a Framework 13 and some older MacBooks. The Framework suits the slow run, which would leave the
Mac free. It runs Linux. Its cores and memory, and when the slow run may use it, aren't known yet. The MacBooks stay out unless one machine isn't enough.
The everyday run must never need a second machine, since a laptop can be asleep or away.

**Size:** 97 lines less.

**Worse:** nothing checks a clean checkout after a push. The slow run does, since the Framework gets only the commit.

## Small items

Agreed by Matt, 29 December.

- **S1 (built, `e5e9f4eb`)** `TestSidebarIdentity` and `TestSQLiteEncryption` ran out of time on a busy machine, and get 30 seconds. Two others from the
  logs, `TestSubscriptionLifetimes` and `TestSQLiteRecurringCoalescesDowntime`, had real causes that were fixed before this list.
- **S2 (built, `07b9aeda`)** Stop building for Windows on each run. `e6096ef1` made it unsupported. Keep the 32-bit Linux build.
- **S3 (built, `f45355bb`)** The seven TLA+ models, their runner and most of `docs/formal.md` are gone, 1,155 lines, and with them Java and the
  pinned download. Their 18 faults, planted in the code of both engines, were all caught by the tests we had. The guide keeps a list of
  them. Every five-step order of cache refreshes is now a test, because it caught a fault that nothing else did. The same test for job limits,
  SQLite leases and cable retention caught nothing new, so we dropped those. Removing each `SKIP LOCKED` in turn showed seven cleanups without a
  collision test. They have one now. A new protocol gets a throwaway model, and its counterexamples become Go tests.
- **S4 (built)** Delete the 65 planted mistakes and their runner, about 250 lines. They stayed until the speed work was done. They break when the code they replace changes, and in the logs that remain they found one fault, their own.
- **S5 (built, `14d659ed`)** Delete the compile limits, the binary size limit and the run of all benchmarks. Keep the edit loop of a generated shop in the slow run.
- **S6 (built, `a3eec737`)** Old and new processes share a database, from the last commit that an application took to the new one, on both engines. This
  replaces two fixed old checkouts: 864 lines to about 400. The old program brings its own copy of the test, so it needs no adapter. It takes
  3 seconds, so it goes into the everyday run instead of the slow one. `e46b3bc7`, which an application vendors, passed next to it on
  29 December. Until an application deploys, the old side is this item's own commit.
- **S7 (built, `7af6b32b`)** Delete `docs/archive/COVERAGE-HISTORY.md`, 9,365 lines. Git keeps it.
- **S8 (built, `14d659ed`)** Fold `VERIFICATION_MATRIX.md` and the commands in `CORRECTNESS.md` into one short page. Keep the advice on writing tests.
- **S9 (built, `14d659ed`)** Shorten the runbook and the table in `AGENTS.md` to the two commands.
- **S10 (built, `14d659ed`)** `go vet` runs twice, since golangci-lint includes it. Drop the separate one. The check for known
  vulnerabilities needs the network, so it moves to the slow run.

## Tests that replace the models

Agreed by Matt, 29 December, after Codex and Antigravity compared TLA+, proof tools for Go and tests on the real code.

- **Every short order.** For job limits, SQLite leases, cache refreshes and cable retention, a test runs every sequence of about five steps
  against the real database and checks the rules after each step. Slow operations are split into a start and a finish, so another step
  can come between. Each gets about 15 seconds. One that catches only what other tests catch replaces some of them, or goes.
- **Forced collisions.** One connection holds a lock while another runs a cleanup or claims a job, as `TestSweepWaitsForNobody` does for OAuth.
- **Sockets.** `actioncable` keeps its tests that force one moment, since the order of finished steps doesn't reach its faults.

## Order of the build

From the reviews by Codex and Antigravity. Matt said to begin on 29 December. The old commands keep working until step 7, and `deep` checks each batch until then.

1. **Preparation.** The time limits (S1), the Windows build (S2) and the GitHub workflow (8), each in its own commit.
2. **Models (S3).** First the tests above, which have to catch the 18 faults, then the deletion.
3. **Names (5).** Five `TestLiveRails...` tests and their like get the new names, together with their recorded results. `TestNewApp` runs a browser
   inside an ordinary test, so that part becomes its own test. The marked tests keep running in three engines, the rest in Chromium,
   and the guides once. The everyday run clears the settings for Rails and browsers, so it never uses them by accident.
4. **CRAP (7)** and then **the lists (6)**, each with the planted mistake that targets it. The search for schedule tests, the recorded Rails
   results and the check for fuzz inputs read the lists today, so they change first.
5. **PostgreSQL 18 (2),** with the check in `internal/testdb` and the container. Removing SQL for older versions is a separate commit.
6. **Upgrade (S6).** The old side needs an adapter that fits the commit an application runs. The last commit that passed the slow run and the last that an application
   deployed are two different things.
7. **The two commands (1, 3, 4, S5, S10),** then the old ones go. The lists (6) went with them, since the old commands picked their tests from the lists.
8. **Documents (S7, S8, S9).** About 120 links in `docs/parity.md` alone lead to the coverage history. They'll point to its last version in Git.
9. **The Framework,** then the speed work, then the planted mistakes (S4).

## Making it faster

Matt's idea, 29 December: improve the time step by step, by measurement (agreed). After the build, since the build removes most of the
runs. Each round measures the everyday run, changes one thing about its slowest part, and keeps the change only if the run is
clearly faster, the same tests ran, and they still catch the planted mistakes. So S4 waits until this is done.
Start with `cmd/grail` (145 seconds), Campfire's `web` (113) and `chat` (101), and `job` (98).

**Round 1, built.** The everyday run went from about 3:05 to 1:52. The same 9,411 tests and subtests ran, with the same results.

| Tests alone | Before | After |
| --- | --- | --- |
| Nothing changed since the last run | 141 s | 94 s |
| After a change to `record`, which most packages use | 254 s | 173 s |

- The race detector no longer watches the C code of SQLite that was translated to Go, or password hashing. Campfire's
  test of a room with 65,536 members went from 54 seconds to about 6. A planted race on a value given to the driver
  is still reported. A race inside those packages, or on memory that they read directly, no longer would be.
- Two tests in `cmd/grail` ran alone for 35 seconds while 200 others waited. They now run beside them.
- Applications that these tests generate compile without optimization. One has more than 40 packages.
- The four longest packages start first, and nine run at a time instead of six.

Going from nine packages to twelve made it slower, and leaving out `vet` or the coverage of other packages saved almost nothing.

**Round 2, nothing kept.** `cmd/grail` still sets the time. Its `TestNewApp` customizes one application step by step for
about 35 seconds, mostly alone at the end. Nine or twelve tests at a time instead of six changed nothing. Going further
means splitting that test, so the speed work ends here.

## Second pass

- `web/browsertest/browser.mjs` can start one browser for several scripts and join it through `GRAIL_BROWSER_WS`. Nothing in Grail
  does that now. Either the browser parts use it, if it's faster, or it goes.
- `testcases.Reference` and `browsertest.Run` report `grail.reference`, which nothing reads anymore.
- `tools/checks/names_test.go` follows calls through 120 lines to see which tests need Rails or a browser. The slow run sees that anyway.
- The endurance run takes 15 of the slow run's minutes. Its timing limits also keep other parts from running beside it.
