---
name: verify-grail
description: Run deep or release locally and diagnose failed Grail checks.
disable-model-invocation: true
---

## Local setup

Start OrbStack (`orb start`), Docker Desktop (`docker desktop start`) or Podman (`podman machine start`). Check `docker info` or `podman info`. Grail builds Linux containers and starts PostgreSQL 15–18 with PgBouncer.

- `bin/verify deep` needs `GRAIL_TEST_URL` unset, [browser and Rails dependencies](../../../CORRECTNESS.md#running-the-checks) and `GRAIL_TLC` set to the [pinned jar](../../../docs/formal.md). Check [upgrade paths and revisions](../../../tools/verify/upgrade.go) with `git worktree list`. Add missing ones once with `git worktree add --detach PATH REVISION`.
- Run `bin/verify release` in a clean worktree. It compiles 100 tables, runs both two-hour soaks, then checks PostgreSQL 15–18 and cold module downloads. Archive the dated JSON.

## Diagnose each failed slice

Follow START and heartbeats on stderr. Open each failed `log` in stdout JSON’s `log_dir` under `/tmp/grail-verify-*`. Preserve evidence before using `rerun` to test a hypothesis.

| Failure | What to check |
| --- | --- |
| Test or lint | Isolate the failing assertion or rule with the same tags and shuffle seed. |
| PostgreSQL | Check `containers/postgres-N/log`, then replay a failing schedule with `GRAIL_PG_MAJOR=N GRAIL_SIM_SEED=S GRAIL_SIM_RUNS=1 bin/verify postgres`. |
| Race or soak | Trace conflicting accesses or the blocked operation in the four-second dump. Keep resource samples and race mode. Shorten `GRAIL_SOAK` to isolate the stall. |
| Browser | Match the engine and last event. Synchronize on the missing state transition. |
| Fuzz | Minimize the input into `testdata/fuzz/Name`. Run `go test -race -count=1 -run=Name/hash` in that package. |
| Formal | Trace the first broken invariant. For Replay compare `Observations.tla` with the model. |
| Controls | Distinguish a stale edit or build error from a surviving change. Prove the assertion fails only on the mutant. |
| Coverage or bench | Inspect the profile or compare times in `~/.local/state/grail/verify.jsonl` under matching load. Keep the gate intact. |
