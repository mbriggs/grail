# Grail Guides

Run `go run .` from this directory and open [the local site](http://127.0.0.1:4000).
The blog and shop both use port 3000. Run one at a time. For live edits, run `GRAIL_RELOAD_VIEWS=1 go run .`. Reload the browser after
editing Markdown, templates or assets. Restart after changing Go.

## Add a chapter

1. Write a Markdown file in [web/content](web/content). Start with a title,
   a blank line, a short plain-text summary and another blank line.
   The summary doubles as the page description. Put links and formatting
   in the body.
2. Add each section as `## A useful heading {#durable-id}`. The heading
   links to its section. Keep the ID when you rename it so bookmarks
   still work. Put links to other guides in the body, using root-relative URLs.
3. Add the slug and section to [chapters](web/catalog.go). The list controls
   navigation, search results, the sitemap and reading order.
4. Give each fenced example a check in [the walkthrough](web/testdata/tutorial.mjs).
   Use `chapter(slug, count)` to read the rendered blocks in order.
   The walkthrough rejects an untested chapter or a changed block count.
5. Run `go test ./...`. For the browser walkthrough, set `GRAIL_PLAYWRIGHT`
   to the installed Playwright module path and run
   `go test -count=1 -v ./web -run '^TestBrowserTutorial$'`. Supply
   `GRAIL_TEST_URL` for a dedicated PostgreSQL test server with database
   creation rights to exercise the second backend. The test runs the
   tutorial's shell blocks. Review changes to them like any executable code.
   Set `GRAIL_AXE` to the absolute path to axe-core 4.10.3's `axe.min.js`
   for the same light and dark accessibility checks as CI.
   Set `GRAIL_RAILS_ROOT` to a Rails checkout to exercise its JavaScript
   client alongside the shop's native WebSocket example.

## Write a blog post

Use the same Markdown format in `web/content/blog`. Put the slug first
in `articles` in [web/catalog.go](web/catalog.go). Link to the tested
guide for runnable code. Posts have permanent URLs and appear in the
sitemap. Guide navigation and search stay focused on tutorials.

## Run a build

Build with `go build -o guides .`. The binary embeds the content, views
and assets. Launch it with `GRAIL_ADDR=127.0.0.1:3000 ./guides` behind
a TLS proxy. Leave development reload disabled. Check `/up` for health and
`/sitemap.xml` for the canonical page list. The binary needs no database.
It renders the catalog once at startup. Pages can be cached for a minute.
The authoring directory is trusted source.

The bundled highlight.js module shares the [license](HIGHLIGHT-LICENSE)
and build used in Campfire.
