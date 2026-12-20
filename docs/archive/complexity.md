# Testing a lower CRAP ceiling

Historical study. Commit `b02373bc` adopted a ceiling of 15 without
exemptions. See the [current rule](../../CORRECTNESS.md#crap-ceiling).

The [same full race coverage profile](../../CORRECTNESS.md#crap-ceiling)
at `e9ee0371` yielded scores for 4,845 functions on macOS arm64 with Go 1.27.5.
The maximum score was 29.2. No exemptions applied.

| Ceiling | Over the limit | Complexity alone exceeds limit | Better coverage could suffice | Of those, require 100% coverage |
| ---: | ---: | ---: | ---: | ---: |
| 30 | 0 | 0 | 0 | 0 |
| 20 | 50 | 33 | 17 | 7 |
| 15 | 128 | 97 | 31 | 19 |

At 20, `cmd/grail` accounts for 12 failures, `recordgen` six and `job` five.
Start at 20 and review these changes before tightening the gate. A function
at the complexity limit fails on even one uncovered statement.

Three trials illustrate what a lower score buys.

* **Test an actual failure.** Campfire’s `MessageRef.update` scored 20.9.
  [Rejecting chunk, caption and index writes](../../examples/campfire/chat/files_test.go)
  caught a deliberately ignored error. Combining those blocks with the
  original profile raised coverage from 82.8% to 93.1% and reduced the
  score to 19.1. The implementation stayed the same.
* **Separate two decisions.** In a temporary Go overlay, moving column
  type and literal selection out of `recordgen.queries` split complexity
  29 into 13 and 17. The caller could assemble a relation without knowing
  how to construct a range column. PostgreSQL, SQLite, collision and
  negative compilation checks passed. This is worth revisiting.
* **Reject a mechanical split.** A second overlay moved browser precedence
  into a method on a six-field token struct. Complexity fell from 29 to
  19 and 11. Go tests and the Rails browser comparison passed, but readers
  still had to trace early returns and the display flag in both functions.
  Keep the original until the policy itself becomes easier to follow.
