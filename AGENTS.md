# Local verification

Run Grail builds, tests and benchmarks in place. When isolation is necessary,
reuse a dedicated worktree at a stable path. Repeatedly copying the checkout
to random directories can fill the Go build cache with duplicate artifacts.
