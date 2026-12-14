# Choosing a view engine

Keep HTML-first views as the target. Trial a parsed, reloadable view with
ordinary Go helpers against a compiled equivalent before committing to a
compiler or a public extension API. Neither speed nor extension support
alone settles the choice.

## Application requirements

[Stockroom's form](../examples/store/web/templates/products/form.html)
needs a builder scoped to its children, escaped submitted values and
errors. [Campfire's timeline](../examples/campfire/web/templates/messages.html)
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

## Feedback loop

A Go overlay added a small generated file to Campfire's web package.
Five unique markup edits per generator after warmup, alternating tools,
took 4–10 ms to generate. Generation plus a normal warm application build
took 6.18 s median for templ (5.90–7.49) and 5.97 s for Quicktemplate
(5.83–7.55). The generated actions were compiled but never served.
One instrumented build spent 3.34 s compiling web, 1.51 s compiling main
and 0.52 s linking. Optimizing the generator alone cannot fix this loop.

A separate tiny templ watch server served changed literal text in 204 ms
median (104–207 ms, six edits, polling HTTP every 5 ms). The local
`-trimpath` default broke source lookup. The dev build needed
`-trimpath=false`. Dynamic expression changes still need a build.
An html/template trial reloaded a file, smoke-rendered it and atomically
swapped templates. A malformed edit retained the previous page and
reported the source file. Neither test measured browser repaint.

Next compare a literal change, a field change and recovery from a typo
in the actual applications. Require identical escaping and diagnostics
across development and production. Keep fragment hits cheap by skipping
the helper body and avoid retaining unusually large pooled buffers.

## Can a reloadable view approach direct Go performance?

A [D34](../DECISIONS.md#d34-validate-reloadable-views-before-serving-them)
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
