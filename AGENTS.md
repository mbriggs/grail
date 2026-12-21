# Local verification

| Change | Run |
| --- | --- |
| Iterating | `bin/verify fast` |
| Before commit | `bin/verify full` |
| Browser behavior or accessibility | `bin/verify browsers` |
| Persisted formats or rolling deployments | `bin/verify upgrade` |
| PostgreSQL, pooling or locking | `bin/verify postgres` |
| Modeled protocol or trace | `bin/verify formal` |
| Concurrency, resource limits or cross-engine integration | `bin/verify deep` |
| Release candidate | `bin/verify release` |

Run builds, tests and benchmarks in place. Reuse a dedicated worktree at a stable path for isolation. Random checkout paths can fill the Go build cache.

Use the [local runbook](.agents/skills/verify-grail/SKILL.md) for deep and release setup or when any check fails.

**On failure**, diagnose each failed slice and fix the cause. A passing retry alone leaves the failure open. For a defect, keep a regression test or corpus input that fails before the fix and passes after it. Verify the affected slice, then the original tier. If blocked, report the unresolved failure, evidence and log path.

**Inside engines**, ask who controls the value.

- Assert what must survive a handoff, such as balanced counters, complete wire frames or progress after a loop. After a defect, guard the transition that broke.
- Skip facts guaranteed by Go or just proved locally. Validate database rows, wire data, files, configuration and callback results as external input.
- Propagate `assert.Violation` through engine recovery to the outer crash reporter.
