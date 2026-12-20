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

See the [local runbook](.agents/skills/verify-grail/SKILL.md) for deep and release setup and failure replay.
