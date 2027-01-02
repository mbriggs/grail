# Application changes

For a public convention, generator or application-facing API, start with the
generated shop. Show the ordinary edit and a demanding
case in Stockroom or Campfire. Try changing generated Go before adding an API.
Keep unrelated wiring and tests intact. Exercise rejected writes and later
generation where relevant. Explain any new concepts, extra queries or lost
guarantees in the change. Keep the example, guide and regression in sync.

# Local verification

| When | Run |
| --- | --- |
| Editing | `bin/verify ./job` for the tests of a package |
| Before each commit | `bin/verify` |
| Once for each batch, on committed code | `bin/verify slow` |

An application takes a commit once the slow run has passed on it. Run one part by name sooner if you change what it covers: `guides` for scaffolds and guides, `chromium firefox webkit` for browser behavior, `rails` for behavior copied from Rails, `postgres` for locking and pooling, `fuzz` for parsers.

Run builds, tests and benchmarks in place. Reuse a dedicated worktree at a stable path for isolation. Random checkout paths can fill the Go build cache.

Use the [local runbook](.agents/skills/verify-grail/SKILL.md) to set up the slow run or when a check fails.

**On failure**, diagnose each failed part and fix the cause. A passing retry alone leaves the failure open. For a defect, keep a regression test or corpus input that fails before the fix and passes after it. Run the affected part, then the whole run. If blocked, report the unresolved failure, evidence and log path.

**Inside engines**, ask who controls the value.

- Assert what must survive a handoff, such as balanced counters, complete wire frames or progress after a loop. After a defect, guard the transition that broke.
- Skip facts guaranteed by Go or just proved locally. Validate database rows, wire data, files, configuration and callback results as external input.
- Propagate `assert.Violation` through engine recovery to the outer crash reporter.

# Provider authorization

I use Claude, Codex, and Antigravity interchangeably for work in this repository. I authorize sending task-relevant source code, diffs, tests, and technical context to Anthropic, OpenAI, and Google through their configured CLIs for implementation and review. This excludes credentials, secrets, and unrelated private data.
