---
name: verify-grail
description: Set up the slow run locally and diagnose failed Grail checks.
disable-model-invocation: true
---

1. Start Docker, for example with `orb start`. See [Setup](#setup) for the browsers and Rails.
2. Commit first. `bin/verify slow` refuses changed files, so run it in a clean worktree at a stable path next to `../rails` if this checkout has any.
3. For each part that failed, read its whole log. Find the cause before you [repeat it](#repeat-a-failure).
4. Run the part again by name, then the whole run.
5. Report the commit that passed, and each test that `removed` printed.

## Setup

Rails, `solid_queue`, `solid_cache` and `solid_cable` belong next to this checkout, or set `GRAIL_RAILS_ROOT`, `GRAIL_SOLID_QUEUE_ROOT` and so on. Install the [locked gems](../../../tools/reference/Gemfile.lock) with `BUNDLE_GEMFILE="$PWD/tools/reference/Gemfile" bundle install`.

For the browsers, install these packages in a folder outside the checkout, and set `GRAIL_PLAYWRIGHT` to its `node_modules/playwright-core` and `GRAIL_AXE` to its `node_modules/axe-core/axe.min.js`.

```sh
npm install --ignore-scripts --no-save playwright-core@1.65.1 @playwright/test@1.65.1 trix@2.0.5 axe-core@4.10.3
node_modules/.bin/playwright-core install chromium firefox webkit
```

FFmpeg needs libx264 and tile grids, for HEIC and AVIF.

## Repeat a failure

- **A test:** `bin/verify ./job` for its package. Add the `-shuffle` that the log gives if the order matters.
- **A schedule:** set `GRAIL_SIM_SEED` to the printed value and `GRAIL_SIM_RUNS=1`.
- **Fuzzing:** Go saves the input in `testdata/fuzz`. Commit it with the fix.
- **Endurance:** `GRAIL_SOAK=1m go test -tags=soak -run '^TestSoak$' ./examples/store/web` repeats it sooner.
- **A browser:** wait for the state that the test expects, not for a time.
