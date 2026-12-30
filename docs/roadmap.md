# Grail roadmap

## v0.1 release checklist

- [ ] Rehearse [application evolution](evolution.md) from the generated
  shop with a fresh reader using public docs. Compare the resulting edits
  with Stockroom and Campfire. Record gaps and keep a regression or guide
  correction for each one.

- [ ] **Expose Grail’s Go lint rules before v0.1.** Export
  [Go analyzers](https://pkg.go.dev/golang.org/x/tools/go/analysis) from
  `lint` and an optional [golangci-lint module plugin](https://golangci-lint.run/docs/plugins/module-plugins/)
  from `tools/golangci`. Share each rule in `internal/lint`. Use the host’s
  syntax and type information. Have rules report a stable ID, token
  position and message separately, including for SQL checks. Only the
  CLI should format paths and line numbers for terminal output.
  Share controller discovery and `grail.json`
  domain detection across runners, respecting nested modules.
- [ ] **Verify the same diagnostics in a fresh app.** Compare rule IDs,
  positions and messages across `grail lint`, `analysistest`, a vet tool
  and a custom golangci-lint build. Cover SQL in controllers, database
  calls in views, queries in loops, discarded relations, transaction
  escapes, controller and channel layout, and domain boundaries. Document
  the optional build. Generated apps keep zero-configuration `grail lint`
  for Go, templates, unsaved buffers and syntax checks outside build tags.

The [release audit](https://github.com/mbriggs/grail/blob/14d659ed/docs/archive/COVERAGE-HISTORY.md#v01-release-audit) records the earlier
local checks and known limits. Repeat it after the checks above pass.
[Windows is outside the release scope](archive/DECISIONS.md#d101-is-windows-a-supported-platform).
Publishing requires explicit authorization. After publication, verify
checksum resolution and [installation with the public import path](archive/DECISIONS.md#d57-which-import-path-should-a-released-application-keep).

## After v0.1

- Reconcile the [upstream audit](parity.md) with executable evidence. Identify unsupported cases and intentional differences.
- Exercise bulk writes, owner recreation, rotation and replica lag before sharing application lifecycle policies.
- Try nested edits, translations, asset trees and reload failures in a second app.
- Replay interrupted uploads, provider failures, offline push and rich text attachments against real services.
- Check driver cancellation, lock contention, deferred constraints and lost commits. Measure SQLite startup and migration costs.
- Measure supervision, cache scans, replay and revocation under load on both engines.

## Completion standard

Show the workflow before and after, a failing regression and a real caller.
Check the [design measures](../DESIGN.md#evaluating-a-change) and [verification guide](../CORRECTNESS.md).
Meet the [configured CRAP ceiling](../CORRECTNESS.md#crap-ceiling) without exemptions.
Record intentional differences and unmeasured costs. Repeat the [build comparison](archive/record.md#build-and-application-check-before-controller-work) before expanding generated APIs.

### Evidence required for the view layer

Use the [generated shops](https://github.com/mbriggs/grail/blob/14d659ed/docs/archive/COVERAGE-HISTORY.md#scaffold-onboarding) and
[upload flow](https://github.com/mbriggs/grail/blob/14d659ed/docs/archive/COVERAGE-HISTORY.md#multipart-controls) as public application
checks alongside Stockroom and Campfire.

Apply [the view checks](../CORRECTNESS.md#verifying-views) to the shipped
paths. Keep the Rails fixtures, contextual escaping fuzzers, Chromium
form and Turbo round trips, reload barriers and query counts. Inject a
failure after staging cookies and a partial. The next request must see
neither stale content nor a consumed notice. Compare a shared layout with
two controller types and a standalone partial without request access.

## Campfire replacement

See the [completed reviews](archive/roadmap.md#campfire-replacement).
The [editor checks](../tools/tree-sitter-grail/README.md#verification)
cover bare and block partials without inputs, HTML injection, folds and
incremental edits in Neovim.

- Check keyboard visibility, native sharing and push delivery on a phone.
- Test microphone capture in Firefox and Safari and voice and MP4 playback in Safari.

## Final phase · Grail Guides

The [Guides application](../examples/guides) and [onboarding audit](research/guides.md#guides-audit)
cover the public package inventory, the shop walkthrough on both engines,
independent extensions, accessibility checks and local deployment rehearsal.
Keep new workflows executable alongside the guides.

- [ ] When a release exists, pin its tested catalog and verify links,
  search and canonical URLs within each [edition](research/guides.md#publication-checks).
  Keep stable pages unversioned. Publish edge content only when it differs.
- [ ] Before public deployment, check the actual TLS endpoint, cache
  configuration and navigation with a screen reader. Deployment, DNS
  changes and releases require explicit authorization.
