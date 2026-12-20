---
name: verify-grail
description: Run Grail’s local stress or release checks and turn failures into regression tests.
disable-model-invocation: true
---

## Release

Use a clean worktree at the candidate revision. Follow Linux setup below.
Run `bin/verify release` and archive the dated JSON from the repository root. Release needs no browser,
TLC or upgrade worktrees. The Linux run starts with an empty
module cache and runs both soak builds for two hours. The 100-table compile
runs on the host.

## Deep

Unset `GRAIL_TEST_URL` so upgrades have a disposable cluster. Check the
[pinned worktrees](../../../tools/verify/upgrade.go) with `git worktree list`.
Create missing ones once with `git worktree add --detach PATH REVISION`.
Set `GRAIL_TLC` to the [pinned jar](../../../docs/formal.md).
Install the [browser and Rails dependencies](../../../CORRECTNESS.md#running-the-checks).

## Linux and logs for both tiers

Start OrbStack with `orb start`, Docker Desktop with `docker desktop start`,
or a Podman VM with `podman machine start` when Docker is absent.
Check the selected daemon with `docker info` or `podman info`.
The runner builds its Linux image and starts isolated PostgreSQL 15–18
servers with transaction pooling. Run `bin/verify postgres` to isolate them.

Run `bin/verify deep` for stress checks. Read START and heartbeats on stderr.
Use stdout JSON’s `log_dir` under `/tmp/grail-verify-<tier>-<UTC>-*`.
Open each failed slice’s `log`, preserve artifacts and run its `rerun` command.

| Failure | Preserve and replay |
| --- | --- |
| Schedule | Save the trace and major. Replay with `GRAIL_PG_MAJOR=16 GRAIL_SIM_SEED=123 GRAIL_SIM_RUNS=1 bin/verify postgres` using reported values. |
| Fuzz | Keep the failing file under the package’s `testdata/fuzz/Name`. Run the printed `go test -run=Name/hash` in that package with `-race -count=1`. |
| Soak | Save the race setting, resource samples, stalled operations and four-second goroutine dump. Shorten `GRAIL_SOAK` to isolate it. |

Reduce the reproducer to one permanent assertion, corpus input or mutation
control. Confirm that it catches the original failure and passes after the fix.
Repeat the failed tier and record elapsed time.
