---
name: verify-grail
description: Set up the slow run locally and diagnose failed Grail checks.
disable-model-invocation: true
---

1. Start Docker, for example with `orb start`. Follow [Running the checks](../../../CORRECTNESS.md#running-the-checks) for the browsers and Rails.
2. Commit first. `bin/verify slow` refuses changed files, so run it in a clean worktree at a stable path next to `../rails` if this checkout has any.
3. For each part that failed, read its whole log. Find the cause before you repeat it as [Reproducing a failure](../../../CORRECTNESS.md#reproducing-a-failure) says.
4. Run the part again by name, then the whole run.
5. Report the commit that passed, and each test that `removed` printed.
