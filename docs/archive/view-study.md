> **Historical record.** This document describes an earlier checkout. For current contracts see the [package map](../../DESIGN.md#system-map) and [Guides](../../examples/guides).

# Choosing a view engine

Keep HTML-first views as the target. Trial a parsed, reloadable view with
ordinary Go helpers against a compiled equivalent before committing to a
compiler or a public extension API. Neither speed nor extension support
alone settles the choice.

Paths marked `PG/` refer to the historical PostgreSQL Campfire prototype
under `internal/campfirepg/` at `516acf76`. For example, read `PG/PORT.md`
with `git show 516acf76:internal/campfirepg/PORT.md`. Run commands that
name that directory at the same revision.

## Application requirements

[Stockroom's form](../../examples/store/web/views/products/_editor.html.grail)
needs a builder scoped to its children, escaped submitted values and
errors. Campfire's timeline (`PG/web/templates/_timeline.html.grail`)
needs cheap repetition, fragment reuse and correct URL construction.
Upstream Campfire's rooms/show.html.erb also relies on nested partials
contributing navigation and a footer before the layout runs.

Rails registers handlers by extension (Action View's template/handlers.rb).
Its ERB handler generates Ruby. The template renderer captures the page
before rendering its layout. The capture helper warns that cached blocks
lose content_for effects. [Jinja's extension API](https://jinja.palletsprojects.com/en/stable/extensions/#example-extensions)
lets a tag parse a body and pass it as a callable to a helper. Its
inheritance blocks solve a different problem from contributions at render
time. Grail needs to test both.

A Go html/template prototype rendered a nested composer into a named
footer and appended two head entries in order across 100 concurrent
requests under the race detector. It required named templates and explicit
scope plumbing. A separate Pongo2 RegisterTag prototype exposed a local
value to its body and captured the footer without patching the engine.
A toy per-room cache replayed both strings. Neither proves isolation in
a shared application cache. Replaying a viewer-specific form or token
from a room-wide cache would be wrong.

Escaping matters even in ordinary links. For the search term
`tea & coffee` interpolated into a query parameter, html/template emitted
`tea%20%26%20coffee`. Jet and Pongo2 emitted `tea &amp; coffee`, which
splits the query after HTML decoding. Test the URL received by the server.
A faster HTML text encoder alone cannot replace contextual escaping.

## Rendering costs

Go 1.27.3, darwin/arm64, M5 Pro. Five interleaved passes per fixture.
A pre-parsed or generated page writes a title and 50 articles into a
reused buffer per worker. Each article has a string ID, author and body.
Every timed operation compares the entire output against independently
assembled escaped HTML. Each row contains an ampersand in the author
and angle brackets in the body. The plain variant changes only those
strings. No database, application middleware, partials or cache here.

| Engine | One worker µs/page, median (range) | Bytes / allocations per page¹ | Plain µs/page | Eight clients HTTP µs/op² |
|---|---:|---:|---:|---:|
| html/template | 52.49 (51.79–52.82) | 27,981 / 1,061 | 48.63 | 30.85 (28.75–33.84) |
| Jet 6.3.3 | 13.14 (12.91–13.19) | 107 / 3 | 12.70 | 16.84 (16.27–17.15) |
| Pongo2 6.1.0 | 31.66 (30.75–32.09) | 44,577 / 1,180 | 26.76 | 35.08 (34.07–53.01) |
| templ 0.3.1118 | 15.62 (15.38–15.95) | 25,405 / 406 | 9.02 | 22.21 (20.84–33.82) |
| Quicktemplate 1.8.0 | 7.02 (6.95–7.14) | 1 / 0 | 2.94 | 16.10 (14.44–20.23) |

¹ Amortized, rounded by Go benchmarks. Bytes allocated exclude retained
buffer capacity. In separate profiles templ spent time replacing strings
and formatting values. Jet and Quicktemplate wrote escapes directly.
Quicktemplate provided a useful performance reference with explicit
output directives. Its generated fixture took 112 lines, templ's 137.

² Concurrent wall time divided by completed requests, not latency.
Loopback HTTP with keep-alive, pooled response buffers, status and byte
checks. Some builds ran concurrently. Jet and Quicktemplate overlap.
For one article all five HTTP ranges overlap. A minimal one-input form
took 45–535 ns across engines before HTTP. Prioritize collection costs.
Repeat on real pages with cache hits, misses, mixed audiences and large
responses. Measure tail latency and retained memory under load.

## Campfire render measurements

Keep the typed renderer internal. On the editable timeline it beat the
previous template by 54 µs at the median. A specialized Go loop cost
about one twelfth as much as the typed path. That loop only handles
this one shape. It gives a reason to investigate repeated formatting
and reflection if a real request profile calls for it. It supplies no
evidence for generating every page.

Benchmarks (`PG/web/render_cost_test.go`) on Go 1.27.3,
darwin/arm64, 18-core M5 Pro, load average 1.18–2.13 at the endpoints.
Run each pass in a fresh process so clearing the LRU between runs does
not preserve the previous map capacity. Numbers below are medians and
ranges across five passes. No race instrumentation during timing.

```sh
for pass in 1 2 3 4 5; do
  go test ./internal/campfirepg/web -run '^$' -bench '^Benchmark(TimelineRender|RoomLoad|MessageViewLoad)$' -benchmem -benchtime=2048x
done
```

Each single-worker iteration checks all 18,229 bytes against the previous
html/template. All 40 messages require edit links, escaped author names,
quoted client IDs and formatted bodies. Edit controls bypass shared
article caching. The direct loop preallocates its buffer and omits
support for paging, boosts and attachments.

| Timeline | µs/render (range) | Bytes | Allocations |
| --- | ---: | ---: | ---: |
| Direct Go | 32.8 (32.6–33.4) | 42,678 | 1,042 |
| Prior html/template | 460.6 (457.8–482.3) | 404,399 | 8,911 |
| Typed views | 406.1 (401.3–425.2) | 360,622 | 7,052 |

A separate two-second typed CPU profile attributed 0.59 of the 0.71
sampled seconds under renderList to rendering individual cards. Template
execution included 0.30 s under reflect.Value.Call. These cumulative
costs overlap. At 18 KB per render even the fastest loop produced only
about 555 MB/s, entirely in memory.

### Concurrent room documents

Eight clients continuously render whole rooms with one shared article
LRU. The warm case primes 40 cacheable cards. The cold case starts empty
and changes every card's UpdatedAt on every request. This participates
in the key while leaving the attachment-free markup identical. Each
worker checks every document against the priming render. Throughput
includes fixture updates and output comparison. Latency brackets only
roomHTML. Neither includes SQL, HTTP, socket traffic or queueing before
a worker becomes free.

| Cache | Rooms/s (range) | p50 µs (range) | p99 µs (range) | Bytes / allocations per room |
| --- | ---: | ---: | ---: | ---: |
| Warm | 15,513 (15,177–16,989) | 479 (424–507) | 1,096 (1,050–1,197) | 205,204 / 1,299 |
| Cold | 7,973 (7,778–8,145) | 842 (835–898) | 2,233 (2,140–2,258) | 404,201 / 6,505 |

Eight clients at the median throughput imply about 516 µs and 1,003 µs
per client cycle respectively. Warm hits skip card execution but still
build keys, prepare display data and render the enclosing document.
Process-wide live Go heap change after forced GC was inconclusive on
warm repeats (+0.11 MiB, −0.03 to +0.31) and +52.34 MiB (52.22–52.42)
after 81,920 cold card insertions. The warm baseline already contains
the primed cards. These are heap deltas, not RSS or a bound on retention.

### Editing a room

Loading all room bindings from scratch in a warm process took 667 µs
(662–670), 819,175 bytes and 12,105 allocations. The views generate
zero Go lines. Normal build archives from `go list -export` measured
1,062,238 bytes for internal/view and 130,500,036 for Campfire web.
The latter includes the rest of the application web package.

The Chrome test (`PG/web/reload_test.go`) writes a
temporary editable template, navigates to a local server that explicitly
reloads the room set, waits for DOMContentLoaded and reads the heading.
Run `go test -v -count=1 ./internal/campfirepg/web -run '^TestBrowserRoomReload$'`
with GRAIL_PLAYWRIGHT set. Five interleaved edits per kind after warmup
took 17.14 ms (16.81–19.07) for a literal, 17.16 (17.01–17.43) for a
field, 15.84 (14.68–17.29) for a rejected typo and 16.66 (14.61–17.74)
for recovery. Differences overlap. The fixture returns 422 with the
previous valid document on rejection. Each check requires 40 messages
and the expected heading without injected elements. Assets are blocked.
This excludes a file watcher, browser paint and application startup.

The shipped app embeds its views. Five unique heading edits to room.view
via `go build -overlay` on ./internal/campfirepg after one warmup took
4.578 s (4.484–4.606), with the marker verified in each binary. This
measures a build through link only. The explicit reload experiment
demonstrates the potential feedback loop without promising it in the CLI.

## Feedback loop

A Go overlay added a small generated file to Campfire's web package.
Five unique markup edits per generator after warmup, alternating tools,
took 4–10 ms to generate. Generation plus a normal warm application build
took 6.18 s median for templ (5.90–7.49) and 5.97 s for Quicktemplate
(5.83–7.55). The generated actions were compiled but never served.
One instrumented build spent 3.34 s compiling web, 1.51 s compiling main
and 0.52 s linking. Optimizing the generator alone cannot fix this loop.

After [D25](record.md#pointer-tag-baseline), repeat the generated-file
experiment at `0e8ee7f` with the original trial module and generators.
Add a third overlay editing the actual embedded Campfire profile heading
with the project module. Verify the unique heading in each binary.
Five alternating edits per path after warmup on Go 1.27.3, Apple M5 Pro:

| Edit | Median build including generation | Range |
| --- | ---: | ---: |
| templ | 4.757 s | 4.691–4.792 s |
| Quicktemplate | 4.733 s | 4.616–4.782 s |
| Embedded HTML | 4.658 s | 4.587–4.691 s |

This supports reloading markup. It does not settle template syntax.
Reloading ordinary html/template can avoid the same rebuild. Compare
source diagnostics and safe extension costs before expanding the language.
Keep business logic and complex predicates in Go, where editors can
follow references and check renames.

A separate tiny templ watch server served changed literal text in 204 ms
median (104–207 ms, six edits, polling HTTP every 5 ms). The local
`-trimpath` default broke source lookup. The dev build needed
`-trimpath=false`. Dynamic expression changes still need a build.
An html/template trial reloaded a file, smoke-rendered it and atomically
swapped templates. A malformed edit retained the previous page and
reported the source file. Neither test measured browser repaint.

See the [Campfire edit trial](#editing-a-room) for literal and field changes
and recovery from a typo. Require identical escaping and diagnostics
across development and production. Keep fragment hits cheap by skipping
the helper body and avoid retaining unusually large pooled buffers.

## Can a reloadable view approach direct Go performance?

A [D34](DECISIONS.md#d34-validate-reloadable-views-before-serving-them)
experiment added a whitespace-trimming display helper to each of the
50 articles above. A small parser resolved exported string fields,
slice iteration and registered string-to-string helpers once at load
time. It rejected unknown fields and helpers, bad argument types and
unclosed loops. Rendering walked immutable instructions, indexed fields
with reflect.Value.Field and called a typed function. No generated Go
or per-row variable map was needed.

Five interleaved single-worker passes compared identical bytes and
reused a buffer. All three paths used the same fixture encoder.

| Render path | Median µs/page (range) | Allocations/page |
|---|---:|---:|
| Handwritten Go | 5.94 (5.69–5.95) | 0 |
| Loaded plan with typed helper | 6.44 (6.17–6.52) | 0 |
| Same plan with reflect.Value.Call | 11.04 (10.79–11.36) | 150 |

A separate CPU profile attributed 63% of samples directly to escaping
and 4.5% to field access. In the eight-client loopback test with the
helper, the plan took 13.12 µs/op (12.89–13.59), handwritten Go 12.87
(12.75–13.43) and Quicktemplate 13.16 (12.99–13.53). The ranges overlap.
The parallel rendering smoke test passed under the race detector.

This establishes feasibility for the inner loop only. The encoder
handled HTML text and quoted ordinary attributes in this fixture.
The trial omits contextual analysis, nested helpers, error locations,
layout capture and cold buffers. Repeat with those costs before picking
an engine. Prefer resolving helper signatures at load time where that
avoids reflective calls without burdening application authors.

## Does Stockroom justify a second executor?

A test overlay bound the field names, branches and loops of Stockroom's
[shared fields partial](../../web/form.go) once. Go's html/template still
rendered the surrounding form, URLs and layout. The experiment trusted
the one known partial as HTML. Its first comparison caught different
escaping of plus and NUL. After correcting the encoder, 32 full outputs
matched byte for byte across new/edit, valid/invalid, alert/no alert and
four input strings. Parallel rendering passed the race check. This is
insufficient evidence for accepting arbitrary template edits as trusted
HTML.

Five interleaved single-worker passes, warmed buffers, render only:

| Stockroom page | Standard µs (range) | Bound fields µs (range) | Allocations | Bytes allocated |
|---|---:|---:|---:|---:|
| Edit | 12.26 (11.93–12.46) | 8.35 (8.22–8.53) | 236 → 156 | 5,968 → 5,408 |
| Invalid edit | 14.46 (13.99–14.49) | 8.94 (8.78–9.05) | 269 → 157 | 6,712 → 6,720 |

The five-reviewer panel recommended starting with one checked loader
and html/template. A second executor would need to prove the safety of
every eligible fragment and its insertion context. An edit that adds a
URL or a nested partial could silently lose the optimization. The best
case for acting sooner is the cumulative allocation cost of repeated
reflection on a busy timeline.

## What actually repeats in Campfire?

After the review, a test overlay rendered the timeline (`PG/web/templates/_timeline.html.grail`)
with 40 loaded messages, two authors, 20 edit links, escaped names and
rich text. Each operation checked the full output. The article contains
URLs, nested templates and rich HTML, so the proposed restricted executor
would skip it. A warm allocation profile attributed 44% of bytes directly
to reflect.(*structType).FieldByNameFunc. Naming the embedded field
explicitly (`.Message.Creator.Name` instead of `.Creator.Name`, and
similarly for the other message fields) avoided repeated searches while
preserving Go's contextual escaping.

| Timeline | Promoted fields µs (range) | Explicit paths µs (range) | Allocations | Bytes allocated |
|---|---:|---:|---:|---:|
| Warm fragments | 462 (442–470) | 359 (350–376) | 7,802 → 5,202 | 263,792 → 146,354 |
| Clear fragments each render | 550 (521–589) | 452 (433–454) | 9,162 → 6,562 | 502,811 → 385,596 |

Five interleaved passes on one worker. The second row includes cache
clearing. Neither row includes a database or network. Attachments and
boosts were absent. Test explicit paths with those cases before changing
the application. Profile allocation pressure and latency under actual
traffic before revisiting another executor.

## Generated typed pages

Compared with `00218aa`, the [scaffold](../../cmd/grail/scaffold/controller.tmpl)
replaces the screen switch and per-resource renderer with four typed page
bindings and one shared application controller. A rejected write selects
a registered view by name. [TestNewApp](../../cmd/grail/new_test.go) edits a
helper, renders a card inside and outside Show and adds a second resource
on PostgreSQL and SQLite. Embedding a bare directory omitted underscore
partials, so the scaffold uses an explicit HTML glob.

For a SQLite Product with name and inventory count, controller and rendering
Go fell from 151 lines to 147, including 32 shared lines. Template source
grew from 41 lines in one file to 52 in seven, three shared. Each further
resource reuses the layout, form, field markup and helper. Record generation
and database operations stayed the same. Framework and generator Go grew
by 127 lines excluding template source, tests and examples. Keep the bindings for reuse and
startup validation. The first resource alone saves no total source lines.

A local overlay replayed 12 HTTP results including empty index, rejected
writes, escaped names and a count above 32 bits. Status, Location and parsed
HTML matched after normalizing whitespace-only nodes, attribute order and
masked tokens. The old shop served as the regression reference.

Go 1.27.3 on an Apple M5 Pro, darwin/arm64. Median of five alternating
warm main-file edits and links, with dependencies cached.

| Program | Previous bytes | Current bytes | Previous build | Current build |
| --- | ---: | ---: | ---: | ---: |
| JSON action | 9,872,914 | 10,198,002 | 211 ms | 216 ms |
| SQLite shop | 27,757,458 | 28,372,594 | 404 ms | 413 ms |

Keep the entry points in web given these warm costs. This comparison
doesn't measure cold dependency builds. Three 300 ms samples of a
GET /products/new through Routes including request and recorder creation
gave medians of 16.4 to 17.9 µs, 18,580 to 22,561 bytes and 206 to 281
allocations per request. The new path pays more even without database
work. Reloading all four pages from disk took a median 363 µs, excluding
file watching. The generated binary embeds its templates.

## Shop edit latency

A separate SQLite shop used the current public generator with Product
(name and inventory count), Person (active, email and bio) and Review
(product reference and body). Its request tests and generation check
passed with a local module replacement and no direct Grail internal
imports. The unstripped binary was 32,078,434 bytes.

On Go 1.27.3, darwin/arm64, Apple M5 Pro, alternate a heading edit in
`web/templates/products/new.html.grail` with a heading edit in
`web/products.go`. Use a fresh string for every edit and time
`go build -o ../shop-preview .` after saving. Discard the first pair.
Five warm builds per file gave median 1,118 ms for embedded markup
(1,114–1,121) and 1,147 ms for Go (1,114–1,218), excluding restart.
An earlier run overlapping external tests gave 1,156 and 1,194 ms.

In the same app, pass `os.DirFS("templates")` to `web.LoadViews` from
the web package with the four Product pages. Alternate two headings on
disk, time `views.Reload(files)` and serve GET /products/new through the
form and HTML middleware. Check the new heading in each recorder. Five
300 ms samples gave these medians, excluding the file write and any watcher.

| Path | Time | Allocations | Bytes |
| --- | ---: | ---: | ---: |
| Already loaded | 15.9 µs | 304 | 23,581 |
| Reload and first render | 326 µs | 5,586 | 379,149 |

The generated app still embeds templates. The reload measurement uses
an explicit disk-backed registry for one resource. It includes no database
queries or network. Rebuilding embedded markup costs about as much as a
Go edit. Reload on change is worth keeping separate from steady requests.

The multipart change adds one generated check per controller and 41
framework lines for checking file parts and selecting an optional file.
Campfire's upload code shrank by five lines. Stockroom added five.
The acceptance app adds an application-owned import function and two
controls. The checks themselves add no database statements. The timings
above do not isolate multipart parsing or upload allocations.

## HTML lookup and HTTP build cost

Rails' Action View resolver separates format and handler and also accepts
less specific filenames. For D48, Grail requires an exact `.html.grail`
entry. Literal partials and layouts use the same suffix. With both old
and new files present, the original partial resolver silently selected
`_card.view`. [The comparison](../../internal/view/resolver_test.go) checks
the rendered page against Rails, removes each HTML file in turn and
requires a failed reload to leave the last good page intact. This covers
one format and one handler. Mail still needs its own text execution path.

On Go 1.27.3 darwin/arm64, `go list -deps ./web` reported 219 packages.
A Go build overlay adding a blank import of `grail/internal/view` to web
raised that to 225, adding the renderer, go/ast, go/build/constraint,
go/parser, go/scanner and go/token. A minimal JSON server using web.Action
grew from 9,872,914 to 9,874,290 bytes. Five alternating warm builds
after comment edits took 206–211 ms without the import and 209–214 ms
with it. These times include linking. They exclude cold compilation
and actual view calls. The unused import alone gives little reason to
split application-facing HTTP and view helpers. Repeat with live bindings
before drawing conclusions about the scaffold.

The suffix change added seven framework lines including comments, renamed
25 files and changed no application line counts, generated code, query
counts or public APIs. Render allocations were unmeasured.

## Fresh scaffold helper trial

At e5684aa, generate a SQLite shop with `grail new`, scaffold
`Product name:string inventory_count:integer` and run `db:prepare`.
In three temporary Go overlays, add one application helper that formats
the product name and count as `%s · %d left`. Render a strong element
around its result on Show and independently through StockCard.

| Variant | Application Go lines | Trial framework Go lines | Templates |
| --- | ---: | ---: | ---: |
| Existing page with an html/template card | 162 | 0 | 1 |
| Typed card passed to the existing page | 185 | 12 | 3 |
| Typed index, form and show with a shared layout and card | 149 | 37 | 5 |

The original controller and page totaled 142 lines. Counts include
application setup and the standalone function, excluding tests and the
unchanged domain, records and routes. The last trial deleted productPage,
passed rows, a form or a product directly, and embedded ApplicationHelper
in Products. Its temporary web bridge wrapped the internal renderer,
layout selection, HTTP output and existing form field template. All three
still used ordinary handlers. The repeated layout registrations belong in
the next dispatch comparison.

Run each variant with `go test -overlay ... -race -count=1 ./...`.
All twelve statuses and response bodies matched after masking the CSRF
input value. The generated CRUD sequence included an extra empty index,
invalid submission, missing member, edit, update and deletion. The actual
form token authorized writes. For name `A & <B>` and count 4294967296,
require the escaped standalone result exactly once in Show.

Five 300 ms StockCard runs on Apple M5 Pro gave median 723 ns, 1,000 B
and 22 allocations with html/template and 830 ns, 872 B and 23 allocations
with the typed entry. Both return a string. This measures a warm card
without HTTP or SQL. The trial did not measure build cost or a browser
flow. Retain the CRUD and helper comparisons in the generator tests when
the scaffold changes. These overlays are research only.

### Passing a live template set

At 1cb6bee a Go overlay changed Entry.Render to accept
`interface{ Snapshot() *Snapshot }`. Snapshot returned itself and Set
loaded the current version once on entry. Removing `.Snapshot()` in
Campfire's profile and message editor saved no lines. The profile
sections and all 16 editor page and frame cases passed under the race
detector. There were no SQL, generated code or template changes.

Run `go test -run '^$' -bench '^BenchmarkProfileRender$' -benchmem -count=5 -benchtime=300ms ./internal/campfirepg/web`
with and without the overlay. Median warm render times on macOS arm64
were 8.11 and 8.33 µs for an empty profile and 55.3 and 57.9 µs for
50 rooms, explicit snapshot first. Both paths took 129 and 1,192
allocations respectively. These short runs include a response recorder
and do not establish a speed difference. Build cost was unmeasured.

[The reload test](../../internal/view/entries_test.go) pauses the page
inside a Go helper. Replace the helper's snapshot field with a live Set
and pass that set to both Render calls. In three race runs the layout,
page and literal partial stayed old but the helper picked up the new
badge. Loading once per Render cannot pin two Go calls to each other.
Passing one snapshot through both calls keeps all four pieces together
and lets the next page and standalone render see the new version.
Keep the concrete snapshot in the Go signature. Dispatch can take it
once when constructing the request receiver.

## Helper validation and renames

Keep the current expression subset. The two applications exercise
field selection, named loops, boolean guards, method calls, partials and
typed blocks. Campfire keeps file classification in
AudioFile (`PG/web/files.go`) and combines paging and
search state in messageList (`PG/web/message_view.go`).
Neither needs more expression syntax.

The attachment check (`PG/web/message_view_test.go`)
mutates the real audio branch in `templates/_file.view`. A separate Go
test overlay applied the same mutations to the previous
html/template (`PG/web/testdata/message_views.html`)
with the existing audioFile function registered. Each row below used
a fresh parse. For the direct Go check, a call passing m.ByteSize to
ApplicationHelper{}.AudioFile failed compilation at the argument.

| Edit | Previous template | Grail reload |
| --- | --- | --- |
| Unknown helper | Parse failed at line 12 | Rejected at 2:1 |
| Filename → FileName | Rendered without a file, failed at 12:15 with voice.mp3 | Rejected at 2:1 |
| ByteSize instead of Filename | Rendered without a file, failed at 12:15 with voice.mp3 | Rejected at 2:1 |
| Missing argument | Rendered without a file, failed at 12:5 with voice.mp3 | Rejected at 2:1 |

The Grail location is the opening directive. The diagnostic names the
bad field or method, or describes the argument mismatch. Every rejection
retained the same snapshot and the original audio player still rendered.

On `618238b`, gopls v0.24.0 dry runs on the Campfire web package showed
the refactoring limit. Renaming AudioFile to IsAudio changed files.go
and the Go test's function registration. Renaming messageCard.ClientMessageID
to CorrelationID changed message_view.go and fragments_test.go. Neither
edit touched markup. Applying the two diffs separately via `go test -overlay`
let each package compile. Startup then failed at `_file.view:2:1` and
`_article.view:1:141` respectively. A Go build alone cannot establish
template validity. Include startup validation in the edit loop.

The [extension check](../../internal/view/fragment_test.go) implements
WithLabel as an ordinary method taking a typed callback. The page embeds
the helper alongside Content and calls WithLabel inside Append. A
request-free shared partial calls the same method directly. The loader
binds both callbacks through the same code. A plain html/template renders
the expected output in final order, with no capture or caching. Both
viewer orders match that output on misses, hits and uncached renders,
including escaped attributes, title, token and owner controls. Keeping
the private contributions outside the cached region follows the warning
in Rails' `ActionView::Helpers::CaptureHelper#content_for`. The plain
template is simpler when all data already arrives in layout order.

## Can the view language use one executor?

The [D35 decision](DECISIONS.md#d35-how-much-syntax-should-a-view-need)
worked for three real templates. A 294-line test translator parsed a
subset of Go expressions with go/parser, checked fields and calls against
declared types and emitted html/template input before serving requests.
It compiled named loops to range variables and partials to named template
calls. Root references stayed rooted even inside a loop.

The [D36 follow-up](DECISIONS.md#d36-reserve-data-for-the-current-view-input)
translated `data` to Go's template root `$`. Both applications repeated
the comparisons below. Additional cases checked a scalar title, a slice
as the action result, an empty loop, a method on the partial's input
and outer data inside nested blocks. The loader rejected shadowing,
bare fields, implicit method calls and references to caller locals.
Argument errors kept the spelling `data.Paths.Edit` from the source.
The timing table below covers the original trial.

- Stockroom's translated product form matched the original layout in 32
  cases. Six invalid inputs identified the original filename, line and
  directive column, including a bad method argument and wrong partial type.
- Campfire's translated timeline and article matched the original in 128
  combinations of viewer, pagination, search, attachment, boost, body
  and message presence. An independent check covered a search term
  containing spaces, an ampersand and a plus sign.
- A registered wrapper introduced a typed local around its caller's
  content. A nested helper returning an empty string still ran the body.
  A simulated cache hit skipped the body. The wrapper used trusted Go
  template snippets in the same parse, without marking output as safe
  HTML. Both application trials passed under the race detector.

The translator can resolve an exported promoted field once and spell
out its embedded path in the resulting template. The control below
disabled just this optimization. Five interleaved passes on the same
40-message fixture checked identical output on every render. Figures
are median µs per render (range), with the cache clear inside the
second measurement. Translation time is excluded.

| Template | Warm fragments | Clear each time | Warm allocations | Warm bytes |
|---|---:|---:|---:|---:|
| Original | 439 (436–461) | 533 (521–551) | 7,802 | 263,771 |
| Translated, paths unchanged | 445 (441–455) | 533 (531–555) | 7,806 | 263,970 |
| Translated, paths expanded | 357 (352–358) | 445 (440–453) | 5,205 | 146,463 |

Translation alone showed no clear speed difference. Expanding paths
saved about 82 µs and 117 KB per warm page versus the original.
No database statements, generated Go or changes to the applications
were needed. The results measure rendering, not endpoint latency.

The prototype used fixture-specific scanning, wrapper substitution and
limited type checks. It did not implement general extension registration,
source mapping for downstream errors, fragment storage, named capture or
reload. Before expanding fields generally, test ambiguity, inaccessible
embeddings, method resolution and nil embedded pointers. Keep the
existing path whenever equivalence is uncertain.

The loader checks for a method hiding a promoted field. Go's
`reflect.Type.FieldByName` searches fields alone, while
`text/template` tries methods first and takes the address of a slice
element when available. Require explicit qualification even for a value
that happens to be unaddressable in one render. This keeps the same
selector meaningful when a partial moves into a loop.

Four interleaved 300 ms runs of `BenchmarkMessageViewLoad` on macOS
arm64 with Go 1.27.3 took 651–690 µs before the check at 1f64349 and
657–689 µs with it. Both used 12,101–12,102 allocations per load.
The check adds no work during rendering.

## Boolean conditions

The [D37 trial](DECISIONS.md#d37-require-boolean-conditions-in-views)
checked 11 invalid expressions in both `if` and `else if` before
execution. Rendering tests checked named booleans, short-circuiting,
a non-nil pointer to zero and slice length. The trial implements the
comparisons needed by the fixtures, not a full Go expression checker.

Stockroom used explicit ID and string comparisons. Campfire moved
navigation decisions into `ShowLatestLink()` and `Paging()`. The race
run matched the original HTML in 32 form cases and 512 timeline cases,
including independent before and after cursors. Earlier timings cover
the original templates and exclude these changes.

## Controller helpers

The [D38 trial](DECISIONS.md#d38-expose-the-request-controller-as-view)
passed the controller alongside the input to each translated partial.
One shared template set rendered 100 concurrent requests, alternating
guests and signed-in viewers. Two levels of partials checked the viewer,
escaped output and per-controller helper call counts. The loader
rejected private fields, incompatible arguments and attempts to bind
`view` as a local. A method taking a context ran when the input
explicitly supplied one. This test used a controller fixture. The
application comparisons still use their original entry points.

## Wrapper partials

Rails' Action View rendering helper passes a block to a partial layout.
Campfire's `message_area_tag` wraps caller content in markup that binds
several controllers. The trial moved the opening and closing markup
from registered Go template snippets into application HTML files.
The loader expanded each wrapper around its caller at load time so
html/template could escape both together.

Under the race detector, Stockroom's 32 complete pages matched the
original bytes after extracting the form panel. Separate tests checked
one builder call, a zero-valued binding, nested blocks, escaped card
titles, URL filtering and skipping work on a simulated cache hit.
The loader rejected missing or duplicate yields and access to caller
locals from the wrapper. Campfire's 512 unchanged timeline cases passed
as a regression check.

This experiment supports a single yield site. Callers can nest blocks,
but a wrapper cannot invoke another wrapper yet. It does not measure
expansion cost, implement fragment storage or test Rails yield arguments.

## Action View helper inventory

Group the 26 modules included by Rails' `actionview/lib/action_view/helpers.rb`
by the work a port needs to preserve. These are candidates for trials.
Naming a capability here makes no commitment to a Go method.

| Rails helper families | What Grail should supply | What the application writes |
|---|---|---|
| Text, Number, Date, Translation | Standard formatting for counts, truncation, numbers, money, sizes and time distances. Test rounding, irregular plurals, locale and time boundaries. | Domain wording, translations, currency and time zone choices. |
| Tag, Navigation, Url | Conditional class lists, route paths, current-page checks and protected form submissions. Keep request-derived URLs on the controller. | Anchors, attributes, icons and accessible labels in HTML. |
| ActiveModel, Form, FormOptions, FormTag | Field naming, IDs, labels, errors, redisplay, checked and selected values. Share submission behavior across bound and unbound forms. | The permitted input shape, arrangement and custom controls. |
| Csrf, Csp, ContentExfiltrationPrevention | Request tokens, policy nonces and safe form destinations. Check the exact defenses required by each browser-facing operation. | Site policy and approved destinations. |
| AssetTag, AssetUrl, JavaScript | Resolve versioned asset paths. Keep configured hosts separate from request-derived origins. Rely on contextual escaping. | Script and image markup, client behavior and build tools. |
| Controller, Rendering, Capture, Cache | Carry the receiver, partial input, named content and fragment lifetime through rendering. Check the same layout on hits and misses. | Controller helpers, wrappers, cache keys and audience boundaries. |
| OutputSafety, Sanitize | Keep ordinary values escaped. Use the existing rich text boundary for accepted markup. Avoid a general raw-string helper. | Choose when a field contains rich text. |
| AtomFeed, Debug | Start with Go's XML encoder and explicit development diagnostics. Revisit shared behavior with a port that needs it. | Feed structure and deliberate selection of diagnostic fields. |

### First comparison

At `91e00bb`, counting literal occurrences under both applications'
`web/templates` directories gave the following. These are source sites,
excluding markup emitted by [shared fields](../../web/form.go).

| Application | Anchors | Forms | CSRF partial calls | Explicit method overrides |
|---|---:|---:|---:|---:|
| Stockroom | 10 | 5 | 4 | 1 |
| Campfire | 37 | 22 | 19 | 11 |

Rails' `navigation_helper.rb` builds the button and passes its contents
to `form_tag`. The tests in `navigation_helper_test.rb` cover block
content, destinations and token behavior. Upstream Campfire's
`messages/boosts/_boost.html.erb` supplies data attributes, an icon and
screen-reader text. Compare a single call for sign out (`PG/web/templates/room.html.grail`)
with a form wrapper around an ordinary button for the boost case.
At that point Stockroom's shared fields inferred PATCH from the record
ID while Campfire wrote overrides by hand.

### Local submission trial

Sign out (`PG/web/templates/room.html.grail`) uses
`{{ view.ButtonTo("Sign out", "/session", "DELETE") }}`. The
[Stockroom editor](../../examples/store/web/views/products/_editor.html.grail)
passes the destination and method through the same [submission policy](../../web/submission.go)
and keeps the version and layout in its own partial. The controls
template renders fields and validation errors. Existing callers of
`fields` still get their PATCH override. No application needs to pass
an attribute map to describe a button.

The first two sites cost 65 net framework lines and 10 net application
lines. No generated code, public Go types or database statements changed.
The editor needs an extra Go method to choose POST or PATCH. Keep the
helpers internal while evaluating reuse. In particular, Campfire's
boost controls (`PG/web/assets/boosts.js`) live outside
cached markup and submit dynamically chosen destinations. A form in each
shared card would break the viewer isolation contract.

Three alternating 300 ms runs with a Go overlay against 9fcefa4 on Go
1.27.3 darwin/arm64 measured the following medians. External verification
overlapped the run, so elapsed times are noisy.

| Workload | Previous | Shared submission |
| --- | --- | --- |
| Stockroom invalid edit | 11.73 µs, 7,900 B, 200 allocations | 12.67 µs, 8,846 B, 229 allocations |
| Campfire room with 40 messages | 546 µs, 404,766 B, 7,367 allocations | 469 µs, 404,828 B, 7,444 allocations |

The web package archives grew by 7,348 and 16,698 bytes respectively.
Rebuild latency was unmeasured. The extra template executions cost
allocations even for a single button.

### Repeated buttons

[BenchmarkBoostButtons](../../web/button_test.go) compares
the short helper and a partial wrapping a button with an icon and an
accessible label. The fixture uses distinct paths and one masked token.
The partial is a comparison fixture. Live Campfire keeps its buttons
client-side so a shared card never carries a viewer's token.

Against 0374a76, preparing the two fixed hidden inputs once removed a
nested template execution from each wrapper. The action and button label
still use contextual escaping. Only the token in a quoted value needs
explicit HTML escaping. The verb comes from a closed set.

| Render | Before | After |
| --- | --- | --- |
| 50 simple buttons | 163 µs, 204,836 B, 3,520 allocations | 136 µs, 194,437 B, 3,270 allocations |
| 50 custom buttons | 140 µs, 186,190 B, 2,825 allocations | 91 µs, 142,929 B, 1,775 allocations |
| Stockroom invalid edit | 11.41 µs, 8,846 B, 229 allocations | 10.56 µs, 8,244 B, 211 allocations |
| Campfire room with 40 messages | 434 µs, 407,288 B, 7,444 allocations | 436 µs, 406,143 B, 7,441 allocations |

Medians of three alternating 200 ms runs on the same Go 1.27.3 M5 Pro
with packages run serially. The Stockroom and Campfire web archives shrank
by 58 and 72 bytes. Four framework lines removed, no net application
lines, generated code, public API or SQL changes. Compile time unmeasured.
For repeated controls prefer a wrapper in the surrounding template.

### Document metadata

Two [named templates](../../web/form.go) consume strings already owned by
the caller. Campfire passes the masked token to the document head.
This removes a dependency on the composer's field names and layout.
The [browser fixture](../../web/meta_test.go) also exercises a caller-supplied
CSP nonce. No application middleware or policy default was added.

Against e648455, three alternating 200 ms runs with the previous sources
in a Go overlay measured the following medians on Go 1.27.3, M5 Pro.

| Render | Before | With CSRF metadata |
| --- | --- | --- |
| Room with 40 messages | 433 µs, 407,288 B, 7,442 allocations | 437 µs, 410,947 B, 7,469 allocations |
| Profile with 50 rooms | 55.24 µs, 54,450 B, 1,183 allocations | 55.99 µs, 54,883 B, 1,192 allocations |

Three framework lines and four net application lines added. No generated
code or statement changes. The Campfire web archive grew by 2,320 bytes.
Compile time and browser latency unmeasured.

## Typed block callbacks

Rails' FormHelper captures the body with a builder argument in
`form_with` and `fields_for`. A Stockroom test overlay at `edafadb`
tried a final Go callback returning `(template.HTML, error)`. The test
bound methods as template functions, constructed callbacks with
`reflect.MakeFunc` and rendered each body into a fresh buffer using
html/template. The templates were translated by hand. This isolates
execution cost and leaves syntax, source mapping and static checks open.

Under the race detector, all 32 form layouts matched the existing bytes.
A zero-argument guard wrapped a repeated two-argument callback. The tests
checked skipped execution, outer data, URL filtering, escaped text and
a failure on the second row reaching the caller without partial output.

Go 1.27.3, Apple M5 Pro, darwin/arm64. Medians of five 200 ms runs with
one CPU, no race instrumentation and a reused outer output buffer.

| Workload | ns/op | B/op | allocs/op |
|---|---:|---:|---:|
| Existing Stockroom layout, invalid edit with alert | 15,123 | 6,776 | 276 |
| Same page, captured editor and wrapper | 19,262 | 13,169 | 327 |
| 50 links, slice range | 85,900 | 36,323 | 1,745 |
| 50 links, iter.Seq2 range | 89,121 | 39,747 | 1,853 |
| 50 links, repeated callback capture | 137,198 | 107,871 | 3,313 |

The link comparison includes argument unpacking and joining captured
HTML. Keep ordinary iteration on the existing range path. Measure again
with the actual loader before optimizing the callback implementation.

## Compiled Stockroom form

The initial [BenchmarkEditorBlock](../../examples/store/web/controllers/view_test.go)
measured the form alone. Both arms returned buffered HTML. The block
variant compiled once and called CSRF and field templates through Go
helpers. The benchmark now measures [partial scope](#partial-scope). The earlier experiment measured the whole layout.

| Invalid edit with alert | ns/op | B/op | allocs/op |
|---|---:|---:|---:|
| Existing template | 10,417 | 6,712 | 189 |
| Internal compiler | 16,599 | 15,632 | 298 |

Go 1.27.3 on Apple M5 Pro, medians of five runs using
`go test -bench EditorBlock -cpu 1 -benchtime=200ms -count=5 ./examples/store/web/controllers`.
No application runtime, generated code or database statements changed.
The internal compiler adds roughly 400 lines. No public API was added.
Compiling grail/internal/view with warm dependencies and six compiler
workers took 35.3 ms median over five runs and produced a 481,514-byte
archive. This excludes application compilation and linking.

The loader checks block output contexts against the escape pipeline
inserted by html/template. This currently depends on Go's internal
escaper name and rejects blocks if it changes. Check that assumption
on toolchain upgrades. Template authors supply balanced HTML. Helpers must
respect the [synchronous callback lifetime](#callback-lifetime). This slice checks interpolation
context. General HTML validity remains the author’s responsibility.

## Public action dispatch

[Stockroom](../../examples/store/web/routes.go) binds action methods directly
and keeps its ID guard. Campfire (`PG/web/profile.go`)
prepares the viewer before dispatch. Both use the public controller and
response types. A generated controller uses the same path, with a small
adapter from Show to its existing page template. Template execution now
writes straight into the staged response. The page switch remains for D48.

Compared with 9d3019b, application Go fell by 12 lines in Stockroom and
was flat in Campfire. Framework Go grew by 36 lines including comments.
The scaffold controller and view templates grew by 19 source lines
combined. Formatted output size, compiler time and archive size were
unmeasured. No SQL was added. The [loopback test](../../web/controller_test.go)
and [failure checks](../../web/dispatch_test.go) cover
publication and cancellation. See [web](../../web/README.md#controller-actions)
for the action, response and direct handler choices.

With public dispatch in place, removing the separate Stockroom Products
wrapper reduced rejected creates from 286 allocations and 17,486 bytes
to 265 allocations and about 16,589 bytes. Three 300 ms runs of
`BenchmarkCreateRejected` on Go 1.27.3 darwin/arm64 took 16.7–18.2 µs
before and 15.0–15.5 µs after. This excludes middleware and database
access. The comparison isolates the application simplification within
this change and says little about successful writes.

## Request dispatch trial

[Stockroom Show](../../examples/store/web/controllers/products_controller.go) returns one product.
Campfire Profile (`PG/web/profile.go`) returns the viewer
and their rooms. Each action receives its own controller and explicit
context. The profile template no longer needs Campfire's shared page.
Stockroom Create and Update return a response for rejected input, stale
edits or a redirect with a notice.

Rails' `actionpack/lib/action_controller/metal.rb` calls `new.dispatch`
for each request. Grail copies a controller value. Embed every controller
in the chain by value so that installing Request writes to the copy.
An embedded `*ApplicationController` shared the request slot across
copies and panicked when nil. [The regression](../../web/dispatch_test.go)
checks both cases and allows unrelated pointer dependencies. Layout
registration and direct dispatch check whether the value already has
the pointer receiver's request setter. Go promotes that method to the
value when the chain crosses a pointer.

Five 300 ms runs of `BenchmarkCreateRejected` on macOS arm64 measured
median 16.69 µs before the check and 16.04 µs after it. Both used 311
allocations per response. The small timing difference is inconclusive.
No generated or application changes were needed.

Rails Action Controller's `metal/implicit_render.rb` looks up a template
after an action and sometimes responds with 204 when none exists.
[Dispatch](../../web/dispatch_fixture_test.go) binds a named method to a typed
call once at startup. An implicit HTML action needs its lowercased screen
in the application's existing template set. Missing screens and mismatched
action results fail registration. Application adapters still prepare the
layout or template input. Checking every field, layout and explicit entry
on reload remains D34 and D43 work.

The renderer has a private writer. The outer handler retains its headers
and only receives the staged headers, status and body after success.
This moves notice consumption and alert deletion behind the same error
boundary as rendering. It cannot undo a database commit or a failed
network write. Direct handlers still own streaming and range responses.

### Freezing response headers

At a80a697 the [Stockroom rejection benchmark](../../examples/store/web/controllers/products_controller_test.go)
returned 500 because its request lacked a token. Provide a masked token
through FormProtection before timing Create. Keep parsing and middleware
outside the loop. Compare the working 422 path before and after freezing
headers at the first write. Five 400 ms samples per version on Go 1.27.3,
M5 Pro, gave these medians.

| Header handling | Time | Bytes | Allocations |
| --- | ---: | ---: | ---: |
| Read the mutable map after rendering | 15.96 µs | 20,693 | 310 |
| Clone the map and value slices | 16.00 µs | 21,126 | 313 |
| Copy name and value pairs | 16.00 µs | 20,759 | 311 |

The timing ranges overlap. Use name and value pairs because the outer
writer only needs to append them. Reading the mutable map published late
cookies in the [loopback comparison](../../web/response_test.go).
There are no database calls, generated changes or new public types.

### Cost against 8400583

Go 1.27.3 on Apple M5 Pro, using in-place overlays of the previous
handlers. The show benchmark includes the mux, middleware and PostgreSQL.
The rejection benchmark starts at Create with parsed inputs and no DB.
Medians use five and three 400 ms runs respectively. Repeat show without
concurrent browser tests because they introduced substantial timing noise.

| Measure | Previous | Internal dispatch |
|---|---:|---:|
| [Product show](../../examples/store/index_test.go), queries per request | 1 | 1 |
| Show time, bytes, allocations | 42.8 µs, 25,356 B, 359 | 40.6 µs, 26,034 B, 364 |
| [Rejected create](../../examples/store/web/controllers/products_controller_test.go), time, bytes, allocations | 12.8 µs, 14,639 B, 281 | 13.1 µs, 15,640 B, 287 |
| Stockroom web archive and binary bytes | 26,263,118 and 25,400,338 | 26,644,826 and 25,438,850 |
| Campfire web archive and binary bytes | 129,672,174 and 49,851,122 | 129,764,602 and 49,889,282 |
| Warm Stockroom web edit to test | 0.972 s | 0.977 s |
| Warm Campfire web edit to test | 3.543 s | 3.552 s |

Edit times are medians of three alternating comment edits after warmup,
running `go test -run '^$' -count=1` in each web package. Treat small
timing differences as noise. The extra allocations are reproducible.

This adds 116 framework lines, 59 net application lines and 226 lines
of tests and benchmarks. No generated code or public API changed.
The trial makes response ordering testable in one place and keeps
writers out of the actions. It also asks callers to wire an HTTP
adapter, controller, action and view adapter. Keep it internal.
Before promotion, use resource registration and the typed view loader
to remove the forwarding methods and manual screen adapters. Measure
the result again with the scaffold and browser flows.


### Stockroom member routes

[Product routes](../../examples/store/web/routes.go) now bind Show, Edit,
Update, Destroy and subscription creation through one member handler.
Each request gets a fresh controller after the ID passes validation.
This removes four forwarding methods and the separate delete redirect
path. The tradeoff is that `web.Actions` permits omissions. The HTTP
tests exercise the routes that `web.Resource` used to require by type.
The example shrank by 14 lines with no framework or generator changes.

Against `18b2f0f`, median ProductShow moved from 51.65 to 51.16 µs
with one PostgreSQL query and 415 allocations in both runs. CreateRejected
stayed near 16.1 µs and 311 allocations (five 350 ms samples each, Go
1.27.3, Apple M5 Pro). The web archive grew by 3,420 bytes to 28,005,068.
Keep this for simpler request handling. These timings establish no speedup.

### Stockroom page rendering

Stockroom knows the title and notices before the first byte of HTML.
Its [detail wrapper](../../examples/store/web/views/products/_detail.html.grail)
yields inside the [shared page](../../examples/store/web/views/products/_page.html.grail).
The compiler expands both into one template. The index, product, editor
and unsubscribe entries each take their own data type. The screen switch
and combined page struct are gone. Campfire still needs a second pass
where the body contributes named content to a layout.

The first trial buffered the body, rendered a layout and copied the result
into dispatch. The 100-product index with no subscribers rose from 277 to
417 KB per request. Writing the layout into dispatch's staging buffer
brought this to 375 KB. Expanding the page wrapper inline reached 303 KB.
Preparing both links per row in Go during the existing totals loop avoided
two reflected calls per product and brought the result to 232 KB.

Medians against `5f1498c` on Go 1.27.3, Apple M5 Pro, five 350 ms samples
of `BenchmarkProductIndex`, `BenchmarkProductShow` and `BenchmarkCreateRejected`.
The first three rows each issue one PostgreSQL query. Rejected create
exercises the action without middleware or a database.

| Request | µs before → after | Bytes before → after | Allocations before → after |
| --- | ---: | ---: | ---: |
| Index, no subscribers | 424 → 357 | 276,723 → 231,885 | 7,638 → 6,042 |
| Index, 10,000 subscribers | 1,443 → 1,343 | 336,998 → 292,656 | 8,340 → 6,743 |
| Show | 52.5 → 48.1 | 32,976 → 26,700 | 415 → 359 |
| Rejected create | 16.2 → 14.9 | 20,759 → 17,133 | 311 → 285 |

Application Go fell by 35 lines, templates grew by four and the internal
renderer grew by 17. Generated code and public framework concepts stayed
unchanged. The web archive grew from 28.01 to 28.23 MB. Compile latency
was not measured. The writer path requires a discardable buffer. A failed
nested form can leave bytes in it after staging a flash deletion. The
[HTTP regression](../../examples/store/web/controllers/products_controller_test.go) checks that
the response publishes neither and a retry can still show the notice.

### Action registration and Go tooling

An overlay at `0e8ee7f` replaced startup method lookup with a method
expression. Screen selection still happens outside the action.

```go
dispatch.Implicit("Profile", pages, (*profileController).Profile, (*profileController).render)
```

This removed ten implementation lines and added a reference at each
registration. The Go compiler checks the selected method and its result,
and a rename can follow the reference. The screen name remains a
separate string. Both variants use typed calls once registered.
Stockroom product and flash requests and Campfire profile, rotation and
cross-tab tests passed under the race detector. Ordinary linked builds
changed from 25,438,962 to 25,438,706 bytes for Stockroom and 49,905,890
to 49,888,946 for Campfire. The main gain is compiler and editor feedback.
The internal dispatch trial now uses this binding with a view path.

### Typed view entries

The [registration](../../internal/view/entries.go) pairs a path with concrete
receiver and data types. Method expressions supply both types for implicit
actions. Explicit error pages and partials called from Go declare a typed
entry. Startup and reload check every registered pair before publishing.
Go calls to an entry omitted from registration still fail at render time.
Callers have to pass the same snapshot through nested renders.

Stockroom renders product details and the editor through this path.
Campfire renders its profile form inside the existing room-list page.
Both still need adapters for the old layouts. The [editor comparison](../../examples/store/web/controllers/view_test.go)
keeps the old form as a byte oracle for 32 combinations.

| Stockroom workload | Previous dispatch | Typed entry with existing layout |
| --- | --- | --- |
| Product show, one query | 40.6 µs, 26,034 B, 364 allocations | 48.9 µs, 32,839 B, 416 allocations |
| Rejected create | 13.1 µs, 15,640 B, 287 allocations | 18.5 µs, 24,425 B, 397 allocations |

The right column gives medians of three 400 ms runs on the M5 Pro.
The earlier dispatch measurements above came from a separate run.
The editor comparison in the same build isolates a substantial cost.
The old template took 8.25 µs and 189 allocations. The typed block with
fragment helpers took 13.63 µs and 297 allocations. Measure fragment
capture and callback costs separately before extending block usage.
The current adapters add application code and copying. Keep them internal
until the layout and partial trials demonstrate what they can remove.

### Room list loops

Like upstream Campfire's Users::ProfilesController, the profile action (`PG/web/profile.go`)
partitions rooms before rendering. The template (`PG/web/templates/profile.html.grail`)
iterates twice over short lists of links. Each room appears in one list.
The old layout walked the full room list twice and tested the kind each time.
The new layout receives one rendered body. No query or generated code changed.

```jinja
{% for room in data.Directs %}<a href="/rooms/{{ room.ID }}">{{ room.Name }}</a>{% end %}
```

The internal compiler lowers array and slice loops to Go template ranges.
An empty loop runs its optional else branch without binding an item.
The action input and controller remain accessible as `data` and `view`.
A typed helper block captures the current iteration values when it runs.

An overlay compared the profile body with the templates at `fcf2850`
for every list length from zero through 50, including HTML-sensitive names.
All 51 matched byte for byte. BenchmarkProfileRender (`PG/web/profile_test.go`)
includes grouping, rendering and the response recorder. It excludes the
database. Medians of three 400 ms samples on an M5 Pro follow.

| Rooms | Previous layout | Grouped links with typed loops |
| --- | --- | --- |
| 0 | 4.75 µs, 10,068 B, 73 allocations | 4.42 µs, 7,581 B, 73 allocations |
| 50 | 77.29 µs, 59,940 B, 1,965 allocations | 48.12 µs, 46,653 B, 1,130 allocations |

Grouping in Go and changing the layout both affect this comparison.
The change adds 17 lines to the profile controller and 61 to the internal
compiler and renderer. Template line count stays flat.
An alternating Go overlay rebuilt the Campfire web package after a comment
edit to profile.go. Archive size moved from 129,883,996 to 129,894,854
bytes. Three warm rebuilds took 3.00–7.16 s before and 3.02–3.79 s after.
Concurrent verification makes the timing inconclusive.

### Checked conditions

Stockroom's product page now calls `!data.InStock()` directly. Campfire
follows upstream `users/profiles/show.html.erb` by separating room groups
only when both contain links.

```jinja
{% if len(data.Rooms) > 0 && len(data.Directs) > 0 %}<hr>{% end %}
```

The [internal compiler](../../internal/view/condition.go) checks each branch
of `if` and `else if`, including short-circuited operands. Use booleans,
parentheses, `!`, `&&` and `||`. Compare integers with nonnegative decimal
literals using Go’s six comparison operators. Compare strings with
string literals and pointers, slices or maps with
`nil` with `==` or `!=`. Length accepts slices, arrays, strings and maps.
Keep other comparisons in Go. Template references still require a load
to detect a renamed Go method. A [reload test](../../internal/view/condition_test.go)
checks the method name and original directive location even when the
current data would skip that branch. Go callers get compiler diagnostics
and editor rename support directly.

Five helper methods disappeared. The application change saves seven
production lines overall and the compiler adds 101. There are no new
public Go types, generated files or database calls. The tradeoff is
additional syntax to learn. Keep these operators confined to conditions.

Three 400 ms runs on the M5 Pro included all four combinations of
profile sections (`PG/web/profile_test.go`) in tests.
For 50 rooms, evaluating length and greater-than through separate
template calls took 48.79 µs and 1,167 allocations. Once the compiler
has checked the operand, template truth already answers whether its
length is positive. This reduced the median to 46.70 µs and 1,127
allocations. A nil test still requires equality because an empty slice
can be non-nil. The [editor block](../../examples/store/web/controllers/view_test.go)
took 13.22 µs and 282 allocations against 8.36 µs and 189 for the old
template. Replacing its predicates alone leaves substantial overhead.

Alternating unique comment edits in Campfire's profile controller gave
median web archive rebuilds of 3.11 s before and 3.08 s after on three
warm samples per version. The archive moved from 129,894,854 to
129,892,626 bytes. One build took 6.54 s during concurrent verification,
so the small timing difference is inconclusive.

### Partial scope

The [Stockroom editor](../../examples/store/web/views/products/_editor.html.grail)
passes a submission to [its wrapper](../../examples/store/web/views/products/_panel.html.grail).
The wrapper reads the action, method and hidden inputs from `data`.
Its yield site sees the caller's form. Both use the original receiver.

```jinja
{% render "panel", view.Submission(data) do %}
  {{ view.Controls(data.Form) }}
{% end %}
```

A short name resolves beside the caller. A path with a directory starts
at the supplied filesystem root. The loader prefixes the filename with
an underscore and appends `.html.grail`. It checks each use against that
caller's types, reads each file once per reload and expands nested
markup into one html/template program. The argument binds once even
when the partial uses it twice. Earlier loop bindings stay private.
A wrapper can skip its single yield site. A yield cannot cross a Go
helper callback because that body has its own escaping pass.
Recursive file references fail at load time. Repeated uses add compiled
markup at each site. Measure that tradeoff on a larger template tree.

When the Go escaper identifies a node, Grail uses the preceding tag
offset in the expanded program to report the [original file and tag](../../internal/view/partial_test.go).
This follows the caller across yield and restarts inside helper bodies.
The original error remains wrapped. A template ending in a non-text
context can lack a node, in which case only the enclosing template is
known. Runtime errors still use the expanded program's positions.

`go test ./internal/campfirepg/web -run '^$' -bench '^BenchmarkMessageViewLoad$' -benchmem`
loads a fresh set of room templates with warm process caches. On Go 1.27.3
darwin/arm64, three alternating 400 ms runs with the compiler from
`e9efdfe` overlaid gave median 665 → 667 µs, 798,096 → 819,101 bytes and
12,051 → 12,104 allocations per load. The offset table dies after
validation. Rendering, generated code, public API and database calls
are unchanged. This excludes file watching, rebuilds and browser time.

Upstream Campfire passes two collections to its membership partial.
The Grail profile (`PG/web/templates/profile.html.grail`)
uses two loops with one link partial (`PG/web/templates/_membership.html.grail`).
Only link presentation is covered here. The Rails involvement controls
are separate work. [Live Action View](../../internal/view/partial_rails_test.go)
checks the nested rendering and conditional yield behavior against the
same fixture as the local scope tests.

| Workload | Before at ae253de | With partials |
| --- | --- | --- |
| Stockroom editor | 13.22 µs, 13,525 B, 282 allocations | 9.99 µs, 8,251 B, 210 allocations |
| Stockroom rejected create | 17.93 µs, 23,840 B, 372 allocations | 15.01 µs, 19,343 B, 312 allocations |
| Campfire profile, 50 rooms | 46.70 µs, 46,549 B, 1,127 allocations | 48.00 µs, 46,710 B, 1,128 allocations |

Medians of three 400 ms runs on the M5 Pro. Run
`go test -run '^$' -bench 'EditorBlock|CreateRejected|ProfileRender' -benchmem -benchtime=400ms -count=3 ./examples/store/web/controllers ./internal/campfirepg/web`.
Stockroom's original handwritten template still took 8.29 µs and 189
allocations. The main saving came from deleting the Go panel callback
and intermediate buffers. The two applications lost 16 Go lines and
gained three one-line partials. The internal compiler and loader grew
by 99 lines. No public Go API, generated code or queries changed.

Three alternating warm rebuilds of Campfire web after unique comment
edits took a median 3.60 s before and 3.66 s after. The package archive
grew from 129,892,626 to 129,892,962 bytes. Concurrent verification and
a 6.68 s outlier limit the timing comparison.

### Callback lifetime

Rails Action View's `OutputBuffer#capture` restores its old buffer in
an ensure clause. Grail captures into a separate buffer. A Go helper
can retain the function that opens that buffer. At `e79e4a3` calling
the saved function after the helper returned still executed the body,
even after an error or panic.

The [internal renderer](../../internal/view/view.go) now releases its
references to the request, captured locals and template when the helper
exits. A late call returns an error and empty HTML. A recursive or
overlapping call fails the entire render. An ignored body error stops
later calls from retrying it. Nothing runs under the callback lock
except state transitions.

A helper must still call synchronously. The guard cannot distinguish a
sequential call made by a different goroutine. If the helper exits
while a body is active, rendering waits for the body before handing
the request back. A body that waits for the request to finish can
therefore deadlock. The guard cannot undo effects of code already run.

Run `go test -race -shuffle=on -count=50 -run TestCallback ./internal/view`
and `go test -run '^$' -bench '^BenchmarkCallback$' -benchmem -benchtime=350ms -count=3 ./internal/view`.
One yield took 1.624 µs before and 1.646 µs after on an M5 Pro
(medians). Allocations stayed at 44 and bytes rose from 1,529 to 1,545.
Five alternating warm builds of the internal view package took 79.3 ms
and 79.9 ms median, with archives of 852,124 and 875,012 bytes. The
guard adds 63 net implementation lines. No application code, public
types, generated code or database statements changed.

## Request-free message rendering

Campfire renders the same article and attachment in the timeline, search
results and Turbo Stream updates. Rails' ActionController::Renderer builds
a request and controller for offline rendering. Here the socket path
passes an empty ApplicationHelper and a display record. The conversation
embeds that helper and supplies edit permission and the anchor for HTTP.
The stream still checks session and room membership before delivery.
A shared helper could still read globals. The receiver check only limits
what a template can reach through its inputs.

The comparison (`PG/web/message_view_test.go`) uses
the preceding html/template definitions as a byte oracle. Both paths use
the same emoji formatter. Run
`go test -run '^$' -bench '^BenchmarkMessageViews$' -benchmem -benchtime=400ms -count=3 ./internal/campfirepg/web`.
Medians on Go 1.27.3, M5 Pro, against e86fba7 follow.

| Fixture | Time before → after | Bytes/op | Allocations/op |
| --- | --- | --- | --- |
| 40 messages, timeline | 426.5 → 345.3 µs | 388,503 → 314,872 | 8,747 → 6,556 |
| Single append | 9.95 → 8.19 µs | 8,190 → 6,042 | 216 → 166 |

These fixtures use plain messages with no database access. The existing
emoji lookup stays upstream of stream rendering. Three alternating warm
rebuilds per version after an edit to messages.go took 2.664 and 2.646 s
median. The web archive grew from 129,892,962 to 130,097,870 bytes.

The narrower inputs cost 99 additional application Go lines, with two
fewer template lines. No framework code, generated code, public framework
concepts or SQL statements changed. The remaining page and edit templates
still need bridges to render the typed fragments. Revisit those bridges
when the enclosing layouts move over.

## Controller layout selection

Campfire's profile action gets its surrounding document from
`layouts/profile` by convention. The first [layout lookup](../../web/layout_fixture_test.go)
trial registered against the existing html/template set at startup.
Fragments such as message streams skip lookup.

Rails' actionview/lib/action_view/layouts.rb implements implicit lookup
by calling the parent when a controller's template is absent. Grail
walks embedded controllers, ignoring unrelated helpers, and finally
tries the application layout even when the controller embeds the
framework base directly. Generation and lookup share the same naming
rule for acronyms. The resolver rejects multiple controller parents
at a lookup step. An explicit response choice wins over a controller
choice. An absent explicit name fails setup. No conventional match
leaves the body unwrapped.

[The comparison](../../web/layout_test.go) exercises three
levels of template availability, a controller choice and a response
choice. It runs a fixed expectation table locally and renders real ERB
through ActionController with the reference bundle. This covers static
choices at registration. Rails' dynamic layout callbacks and per-action
filters are outside this test.

Run `go test -run '^$' -bench '^BenchmarkProfileRender$' -benchmem -benchtime=300ms -count=3 ./internal/campfirepg/web`.
Against b169db4 on Go 1.27.3, M5 Pro, median render times moved from
4.50 to 4.44 µs empty and 48.89 to 48.80 µs with 50 rooms. Allocations
stayed at 69 and 1,128 respectively. Three alternating warm rebuilds
per version took 2.676 and 2.637 s median. The web archive grew from
130,097,870 to 130,133,526 bytes. Treat the timing differences as noise.

The trial adds 85 net framework and generator lines and six application
lines. No public API, generated output or SQL changed. The next trial moves
missing-layout handling into shared rendering.

## Named content

Campfire's profile (`PG/web/templates/profile.html.grail`)
sets a title before its layout (`PG/web/templates/layouts/profile.html.grail`)
runs. Both use one receiver per render. The [document head](#campfire-document-head) now uses a typed partial. The typed
page, its partials and the chosen layout compile into one snapshot.
Missing convention candidates can fall back. A read error, broken
template or incompatible receiver prevents publication.

[Content](../../internal/view/content.go) uses the existing Go block
mechanism. A controller can call `c.Title(product.Name)`. A page can
replace it with `{{ view.Title(data.Name) }}`. The layout reads plain
text with `{{ view.PageTitle() }}` and supplies branding and defaults.

```html
{% view.Append("footer") do %}<a href="{{ data.Path }}">More</a>{% end %}
```

The block writes no bytes at the call site. The layout emits
`{{ view.Section("footer") }}` in element content. Contributions take
effect when their bodies finish. An inner write to the same slot
therefore precedes an outer append. Replace discards earlier contributions
even for an empty body. Give each render fresh content state. A standalone
helper without Content cannot call these methods.

[The tests](../../web/dispatch_content_test.go) scan four contributions
in reverse until the last replacement for each slot. An Action View fixture
matches nested ERB capture and escaped title replacement. In the pinned
Rails checkout, direct string replacement with `flush: true` preserved
literal closing title markup. Grail escapes title text in both cases.
A barrier forces a controller-specific layout to appear while a render
using the application fallback is paused. A failed layout also exercises
discard of the staged redirect, cookie and body.

### Cost of profile composition

Using the profile benchmark above against 02fbcfc on the same machine,
the median of three runs changed as follows.

| Rooms | Static layout | Typed layout | Typed with captured navigation |
| --- | --- | --- | --- |
| 0 | 4.44 µs, 69 allocs | 6.15 µs, 96 allocs | 8.58 µs, 138 allocs |
| 50 | 48.80 µs, 1,128 allocs | 51.08 µs, 1,155 allocs | 54.30 µs, 1,199 allocs |

Navigation immediately follows the form, so the example keeps it inline.
Use sections when the layout needs the content elsewhere. At the time, the typed
path added a second capture and a bridge to the shared head. Three alternating warm
builds took 2.636 and 2.637 s median and the web archive grew from
130,133,526 to 130,227,920 bytes. The change adds 120 net framework
lines and six application Go lines, with no new grammar, public API,
generated code or database statements. Shared cache behavior and
automatic file watching remain open.

### Writing the profile layout into dispatch

Campfire needs the completed body before the layout reads the page title.
It can write the layout directly to the response buffer that dispatch
already owns. A failed layout may leave bytes in that buffer. Dispatch
discards them together with the staged status, redirect and cookie.
Handlers that write directly to the network still need a complete render
before committing headers.

Against `296e6aa`, BenchmarkProfileResponse (`PG/web/profile_test.go`)
includes grouping rooms, composing the layout and sending the staged
response to an HTTP recorder. It excludes middleware and SQL. Median
bytes per request fell from 17,785 to 13,643 with zero rooms and from
65,215 to 55,377 with 50. Both saved three allocations. Median times
were 9.14 → 8.44 µs and 59.40 → 56.77 µs respectively (five 350 ms
samples, Go 1.27.3, Apple M5 Pro). The application dropped six lines
and its web archive shrank by 1,078 bytes. Compile latency was unmeasured.
Framework code, public concepts, generated code and queries stayed fixed.

## Shared message fragments

The [internal fragment trial](../../internal/view/fragment.go) registers
an entry with an explicit application and helper revision. Its receiver
must be a zero-size struct. The compiler follows literal partial calls in
source order, including branches a particular request skips. It hashes
length-prefixed paths and sources with the revision and a namespace for
the exact receiver and data types.
The caller supplies the remaining key and a trusted HTML store.
A failed render never writes. An oversized entry still renders.

At `6428c89`, data from `*html/template.Template` and
`*text/template.Template` shared a cache entry. Both pointers have an
empty package path and print as `*template.Template`. The [regression](../../internal/view/fragment_test.go)
renders the same file and key under both bindings twice and expects two
distinct results and exactly two writes. The first fix assigned a random namespace per
process. That lost hits on restart, and SQLite rejected the raw key in a
column restricted to printable text.

The [replica test](../../internal/view/replica_test.go) writes two keys with
a long binary prefix and requires a second process to hit both SQLite rows.
The binding includes pointer depth, import path and type name. Use
package-level types and wrap anonymous or generic roots in named types.
Change the application revision when Go output changes. Hashing the fixed
tree digest with the entire caller key gives a 43-character base64url key.

Compared with `2167d5d`, three runs of `BenchmarkRoomLoad` at 1,024
iterations on Go 1.27.3, M5 Pro gave warm median request p50 of 481 → 482 µs
and cold 896 → 922 µs. Allocations per room were 1,300 → 1,299 warm and
6,506 → 6,505 cold. These runs overlap in timing. The change adds 30 net
internal production lines, no application or generated lines, public API
or database statements. Build cost was unmeasured.

Rails' ActionView::Digestor tracks child templates. A live comparison
changes the root, direct child, grandchild and an unrelated view in turn.
Both systems miss on the first three edits and hit on the last. Like
upstream Campfire's presentation version, a Go helper revision must change
when helper behavior changes. Dynamic Go calls and globals are invisible
to static dependency tracking. A stateless receiver alone cannot establish
that input is safe to share.

Campfire (`PG/PORT.md#message-caching`) hashes the JSON
encoding of its display projection. This assumes valid UTF-8 from the
database. The same Go loop prepares articles for search and timelines.
Broadcasts use the same article renderer. The page pins one snapshot for
the list and articles. Edit controls and anchored messages bypass the
article cache. Existing parsed text caching stays in place. Section
writes, layout selection and token generation belong outside shared work.

Run `go test -run '^$' -bench '^BenchmarkMessageViews$' -benchmem -benchtime=400ms -count=3 ./internal/campfirepg/web`.
Medians on Go 1.27.3, M5 Pro, with the same benchmark overlaid on 50e9756.
The miss workload changes every ID on each iteration. No database or
socket I/O is included.

| Fixture | Time before → after | Bytes/op | Allocations/op |
| --- | --- | --- | --- |
| 40 editable | 358 → 395 µs | 316,250 → 376,103 | 6,556 → 6,995 |
| 40 shared, warm | 287 → 67 µs | 249,513 → 132,910 | 5,243 → 818 |
| 40 shared, misses | 288 → 356 µs | 250,698 → 350,770 | 5,261 → 6,056 |
| Single warm append | 8.40 → 2.62 µs | 6,042 → 3,152 | 166 → 46 |

Separate article buffers cost time on editable pages. Cold misses also
pay for hashing and storing the result. A separate inline private branch
measured 378 µs editable and 88 µs shared. It required another partial
and two rendering paths. Keep one path while measuring realistic mixes
and memory pressure before offering this as a public API.

Three alternating warm builds took 2.676 and 2.683 s median. The archive
grew from 130,227,920 to 130,324,808 bytes. The trial adds 83 internal
framework lines and 32 application Go lines. Public API, generated code
and SQL are unchanged.

## Room and editor sections

Upstream Campfire's `rooms/show/_composer.html.erb` contributes to
`content_for :footer`. Its application layout yields that section.
In Grail the editor (`PG/web/templates/_editor.html.grail`)
appends two deferred scripts between the room's (`PG/web/templates/room.html.grail`)
timeline and composer dependencies. The layout (`PG/web/templates/layouts/messages.html.grail`)
emits them in encounter order. Standalone editing needs just the editor
pair. A matching Turbo Frame reuses the same form without contributing
scripts or rendering a layout. This solves a placement problem that
profile navigation never had.

BenchmarkRoomDocument (`PG/web/document_test.go`) compares
the former templates with the typed documents on Go 1.27.3, M5 Pro.
Medians of three 400 ms runs include rendering the common head and
timeline. The viewer owns all 40 articles, bypassing shared fragments.
Database and network time are excluded.

| Document | µs/op | B/op | Allocations/op |
| --- | ---: | ---: | ---: |
| No room selected | 10.65 → 8.64 | 9,640 → 9,197 | 236 → 151 |
| 40 editable messages | 436 → 433 | 423,927 → 408,417 | 7,413 → 7,369 |

Rendering the timeline into a separate string first took 462,424 B/op
on the populated page. Rendering it directly as a partial keeps one
template snapshot and removes that copy. The populated timings are too
close to claim a speedup.

Three alternating warm edits to `message_view.go` took 2.663 → 2.656 s
median. The web archive grew from 130,324,808 to 130,448,260 bytes.
The conversion adds 108 application Go lines, including projections
and explicit entry bindings. It removes three template function
registrations. Framework code, public concepts, generated code and SQL
are unchanged. Check how much page preparation survives the controller
conversion before recommending this pattern for ordinary pages.

## Scalar form binding

[Stockroom](../../examples/store/web/controllers/products_controller.go) binds the selected columns
into a narrow ProductInput. The alternative, applying a selection to a
loaded Product, suits partial edits. It preserves missing attributes and
returns the original record on conversion failure. Running validation
on that original would check yesterday's name when today's count is
malformed. The form instead validates the submitted name alongside the
count error. A failed form must never reach Save.

Both paths use [the same keys and parser](../../params/params.go). Rails'
`actionpack/test/controller/parameters/parameters_permit_test.rb` covers
the permitted shape. Grail additionally checks target widths and rejects
duplicate scalar values. [The HTML tests](../../web/form_test.go) compare
both paths and check controls outside the selection. [Generated app
tests](../../cmd/grail/new_test.go) add an unselected column after scaffolding
and exercise edited validation rules on both engines.

Against e06ef4e, Go 1.27.3 on M5 Pro, three alternating warm edits to
Stockroom's products.go took 565 → 588 ms median. The web archive grew
from 26,887,150 to 27,618,528 bytes. Three 400 ms runs of
`go test ./examples/store/web/controllers -run '^$' -bench BenchmarkCreateRejected -benchmem`
gave 14.88 → 14.91 µs, 19,344 → 19,400 bytes and 312 → 311 allocations.
That path renders an HTTP rejection with no database. Successful saves
have unchanged SQL.

The framework adds 38 lines across params and web. Stockroom adds six.
The scaffold adds a params import and a selection with one entry per
field. Record generation is unchanged. Bind accepts a Selection, Key
resolves permitted names and Scalar replaces the separate web parser.
Integer now covers both widths, replacing Int64. The selection repeats
column names beside the typed input assignments. This buys an independent
check on which controls may read input, at the cost of another declaration.

## Multiline fields

[The scaffold](../../cmd/grail/scaffold.go) maps `:text` to `web.TextArea`
and retains `web.Text` for `:string`. Both bind strings. [The browser
round trip](https://github.com/mbriggs/grail/blob/14d659ed/docs/archive/COVERAGE-HISTORY.md#multiline-text) preserves leading blank lines
on rejection. Campfire's two handwritten textarea tags each add one
newline. The scaffold adds four bytes per multiline binder and ten
bytes for textarea styling per page. Generated record code and SQL
are unchanged. The shared template and generator add 15 net lines.

Adding another generic `eq` to the shared fields template increased
Stockroom's rejected create from 311 to 331 allocations. Comparing kinds
with a typed template function instead took 301 allocations. Against
a30c0d8 the final [rejected create](../../examples/store/web/controllers/products_controller_test.go)
used 19,023 versus 19,400 bytes and 15.04 versus 15.43 µs median over
three 400 ms runs on Go 1.27.3, M5 Pro. Three alternating warm edits
to products.go took 587 versus 584 ms median. The Stockroom web archive
grew by 40 bytes. These measure overhead on an existing single-line
form. They exclude browser time and storage of long text.

## Controller filter costs

Stockroom moved the member ID check from a wrapper on individual handlers
to one declaration selecting five actions. The controller gained 18 Go
lines and route setup lost nine. Scaffolded CRUD registration stayed the
same length. The framework added 456 net Go lines for named action binding,
filter declarations, selector checks, inheritance and safe callback
execution. The ordinary single-action path still takes a method directly.

On Go 1.27.3 darwin/arm64, five 300 ms runs of
`BenchmarkProductShow` took 47.8–49.8 µs before and 43.7–44.9 µs
after, with one SQL statement and 341 allocations in both. The first
version allocated twice more per request. Binding leading before filters
separately at startup removed that cost. Rejected creation remained at
281 allocations, no SQL, with median times 17.2 and 17.1 µs. These
sequential samples establish no speedup. With a source overlay for the
previous bindings, `go list -export` measured the web archive growing
from 1,546,154 to 2,292,926 bytes and Stockroom web from 28,107,868 to
28,433,170. Compile time and inherited around-filter cost remain
unmeasured. [Ordering and failure checks](https://github.com/mbriggs/grail/blob/14d659ed/docs/archive/COVERAGE-HISTORY.md#controller-filters)
cover the extra behavior.

## Campfire message dispatch

Upstream Campfire's `MessagesController` scopes a room, selects a message
for member actions, checks administration for edits and wraps Index in
read caching. It hashes the rendered HTML because an author or boost
can change it independently of a message edit. The Go port checks
membership again under the room lock for writes. Its HTML Create and
Destroy redirect, while Turbo requests receive an append or remove.

We tried all six actions with `web.BindActions`, a session and room
filter and a member ID filter. A second version retained
the two typed guards (`PG/web/messages.go`) shared by
boosts and streamed file routes. Both pin the view set before session
lookup, prepare the visible articles once and use the same existence
query to distinguish a missing room from an empty timeline. The old
handlers selected a snapshot after database reads and loaded the entire
room for that check.

BenchmarkTimelineRequest (`PG/web/timeline_bench_test.go`)
includes the HTTP router, session, PostgreSQL reads, 40 messages,
rendering and validator check. Two 200-request samples per case on Go
1.27.3 darwin/arm64, M5 Pro, using in-place overlays against c5e76d2.

| Path | Added production Go lines | Campfire web archive bytes | 200 bytes / allocations per request | 304 bytes / allocations per request |
| --- | ---: | ---: | ---: | ---: |
| Original | 0 | 133,709,260 | 532–534 KB / 7,609 | 494 KB / 7,603–7,604 |
| Controller | 88 | 133,992,286 | 539–540 KB / 7,588 | 482 KB / 7,582–7,583 |
| Shared guards | 21 | 133,588,888 | 519–520 KB / 7,577–7,579 | 481 KB / 7,572–7,573 |

Keep the shared guards. Both alternatives keep the same statement count,
including one access check before paging. Neither changes framework or
generated code. The controller added a second set of selectors and a
response adapter for the same room errors. The guards also serve direct
downloads. They use `web.Send` for the single-message wrapper and
finish rendering the timeline before `web.ServePrivate` computes its ETag.
Compile time was not isolated. The short runs do not establish a speedup.

The reload test (`PG/web/reload_test.go`) changes both
the article and timeline during session lookup. The original handler
returned the new markers on the first GET. Both alternatives keep the
old tree, then a request with the previous validator gets both markers
and a new validator. The third request gets an empty 304. A successful
fragment can be reused independently of the enclosing page. Failure to
render the HTTP response cannot roll back an already committed message.

## Timeline revalidation

The timeline (`PG/web/messages.go`) resolves the user,
room access, message page, visible references and emoji on every read.
The strong ETag covers the resulting display values, paging and both
[fragment digests](../../internal/view/fragment.go) in the request snapshot.
An author rename can invalidate the result without touching a message.
An out-of-range JSON timestamp falls back to hashing the rendered bytes.

BenchmarkTimelineRequest (`PG/web/timeline_bench_test.go`)
uses 40 editable messages and PostgreSQL over a Unix socket.
Three consecutive runs of 200 requests per case on Go 1.27.3 darwin/arm64,
M5 Pro, before (f66ce41) and after the change, including session lookup.

| Response | Before µs | After µs | Before KB | After KB | Allocations before → after |
| --- | ---: | ---: | ---: | ---: | ---: |
| 200 | 660–699 | 704–713 | 515 | 532–536 | 7,507–7,508 → 7,529–7,531 |
| 304 | 649–659 | 241–250 | 476–477 | 172–173 | 7,502–7,503 → 960–961 |

The first trial returned rendered bytes and allocated 595–599 KB on a
200. Writing straight into the deferred buffer removes that conversion.
Keep the extra version calculation for timeline revalidation. It saves the
article and enclosing template executions on a hit. It costs memory on
a miss and saves no database queries. These sequential samples establish
neither production hit rates nor a precise latency penalty on a miss.

## Stockroom field rendering

Stockroom's [editor](../../examples/store/web/views/products/_editor.html.grail)
and subscription form now render [one partial](../../examples/store/web/views/products/_fields.html.grail)
against two concrete form types. The application owns three control
kinds. The generated shop's editable partial also handles checkboxes,
dates and multiline text. Both use the request's form helpers and
`Form.Method()` for the editor. The submission wrapper owns the token
and method override. The application no longer turns an intermediate
string into trusted HTML.

Against 117ee93 this removes 27 net production Go lines and adds nine
template lines. The remaining Stockroom web package has 608 production
Go lines including the API and routes. No framework API, generated code,
SQL or database round trips changed. Editing a control now changes the
embedded template, which still requires a rebuild in Stockroom.

Five 300 ms runs of `BenchmarkCreateRejected` in `examples/store/web`
on Go 1.27.3, darwin/arm64, Apple M5 Pro, measured these medians.
The action binds bad input and renders a 422 to a recorder. Form parsing
and middleware are outside the timer. Runs were sequential, so treat
elapsed times as indicative. The editor-only fixture also switched from a
short constant token to a real masked token. Compare the HTTP benchmark
for equivalent input.

| Rejected create | µs | B/op | Allocations |
| --- | ---: | ---: | ---: |
| Go helpers invoking html/template | 16.93 | 18,086 | 308 |
| Typed fields partial, original submission helper | 14.80 | 15,443 | 265 |
| Typed fields partial, scaffold submission expression | 15.44 | 15,812 | 277 |

A test overlay rendered the same invalid edit with a French header,
escaped notice and reload link. It moved the outer page wrapper from a
literal partial around the detail block to `web.WithLayout`, replacing
the title argument with `view.Title` and yield with the captured body.
The outputs matched after trimming outer whitespace. Over five 300 ms
runs, the wrapper used 14.69 µs, 12,488 bytes and 261 allocations.
The registered layout used 15.33 µs, 13,604 bytes and 275 allocations.
Keep the wrapper here. It already has its title and can stream into the
response buffer. A layout that needs sections contributed by the body
has a reason to capture the body first. These runs did not measure
compiler memory or rebuild latency.

## Campfire document head

The message (`PG/web/templates/layouts/messages.html.grail`)
and profile (`PG/web/templates/layouts/profile.html.grail`)
layouts render the same head (`PG/web/templates/layouts/_head.html.grail`).
As in Action View's `TemplateRenderer#render_with_layout`, the page
runs first so the layout sees the title and deferred scripts. Each
layout passes its token to the head. The profile uses the same request
helper for its two forms. A Turbo Frame still bypasses the layout.

Previously, the layouts called a Go helper that rendered the head through
a separate html/template set and returned trusted HTML. The typed layout
now captures the head and its asset references in its own snapshot.
Older pages still use html/template. Both engines read one
static asset list (`PG/web/templates/layouts/_assets.html.grail`).
Keep it free of expressions. Each engine owns its own document opening,
title escaping and metadata. This repeats three lines of boilerplate
and keeps script order identical. The legacy templates change on rebuild.

Medians of five 300 ms runs on Go 1.27.3 darwin/arm64, Apple M5 Pro,
against 2a721bd. Run `BenchmarkProfileResponse` and the typed cases of
`BenchmarkRoomDocument` in `internal/campfirepg/web` with `-benchmem`.
The profile fixture has no request token. The room fixture includes a
token and renders editable messages outside the fragment cache.

| Render | µs/op | B/op | Allocations/op |
| --- | ---: | ---: | ---: |
| Profile, no rooms | 9.58 → 9.09 | 17,240 → 16,115 | 145 → 136 |
| Profile, 50 rooms | 57.35 → 57.15 | 56,398 → 55,040 | 1,207 → 1,198 |
| Room, no selection | 13.70 → 12.94 | 15,600 → 13,659 | 240 → 225 |
| Room, 40 messages | 439 → 443 | 411,033 → 407,942 | 7,480 → 7,460 |

The populated timings are close. The change saves 11 net production Go
lines and adds four template lines. Campfire web has 3,464 production Go
lines at this point. Framework code, generated code, public API and SQL
are unchanged. These runs exclude rebuilds and database work.

## Campfire search and single messages

The single message (`PG/web/templates/single.html.grail`)
renders the same timeline partial as the room. Search (`PG/web/templates/searches.html.grail`)
gets a message list and recent searches. Both use the messages layout.
This removes the two html/template calls across engines and binds each
document to the snapshot that rendered its cards. The standalone timeline
still has its own validator and the same response bytes. Search now puts
its masked form token in the head as well. Single messages have no forms
and receive no token.

BenchmarkListPages (`PG/web/document_test.go`) compares
the previous templates with typed entries in the same binary. Both write
to fresh buffers with editable messages. The medians below cover five
300 ms runs with `-benchmem` on Go 1.27.3 darwin/arm64. These measurements
exclude HTTP staging, SQL, startup and rebuilds.

| Render | µs/op | B/op | Allocations/op |
| --- | ---: | ---: | ---: |
| Single message | 14.20 → 16.62 | 11,561 → 13,150 | 228 → 269 |
| Search, 40 results | 432 → 431 | 392,131 → 392,173 | 7,128 → 7,116 |

Keep the shared layout for startup validation and consistent reloads.
The added cost is visible on the single message. Search timings are close.
The two pages add 12 net production Go lines and remove four template
lines. No framework, public API, generated code or SQL changes were needed.

## Development snapshot cost

[BenchmarkViewSnapshot](../../web/development_test.go) binds a catalog page
with one partial also registered as a standalone helper, an application
layout and a missing controller layout candidate. The fixed set loads
once. Development checks real local files. The edit case includes writing
a changed same-size partial and validating the set. Run
`go test ./web -run '^$' -bench '^BenchmarkViewSnapshot$' -benchtime=250ms -count=5`.

| Snapshot | Median time | B/op | Allocations/op |
| --- | ---: | ---: | ---: |
| Fixed | 1.82 ns | 0 | 0 |
| Development, unchanged | 30.7 µs | 3,448 | 21 |
| Write and reload | 117 µs | 58,932 | 619 |

Go 1.27.3 darwin/arm64, Apple M5 Pro, warm local filesystem. This excludes
rendering, network, database and Go compilation. Larger sets and slower
filesystems will increase the cost. Checks serialize within each development
set. Other controllers can proceed independently. [Live shop checks](https://github.com/mbriggs/grail/blob/14d659ed/docs/archive/COVERAGE-HISTORY.md#development-reloads)
cover edit recovery through the CLI.

## Template handlers

Action View [registers handlers](https://github.com/rails/rails/blob/72fd525d9c012ecfe8177eeeb7988000a7cd873b/actionview/lib/action_view/template/handlers.rb)
and [ranks format before handler](https://github.com/rails/rails/blob/72fd525d9c012ecfe8177eeeb7988000a7cd873b/actionview/lib/action_view/template_details.rb).
Its [render tests](https://github.com/rails/rails/blob/72fd525d9c012ecfe8177eeeb7988000a7cd873b/actionview/test/template/render_test.rb)
supply a callable that emits Ruby. The [live comparison](../../internal/view/handler_test.go)
delegates the translated source to ERB. Both resolvers select the HTML
page over a native text alternative, the native row over a custom row,
and the first registered custom card over the second.

The shop adds an embed pattern and a registration in its existing loader.
Its stock helper returns a string. Both Go and template callers see the
escaped product name once. Translation runs before the normal compiler
and the digest includes the selected path and translated source. The
development watcher compares original bytes and remembers higher-priority
misses. A translator receives no request data. Its output is trusted template
source, so interpolating untrusted content into that source would bypass
the protection provided by escaping dynamic values.
