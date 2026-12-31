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
   If the chapter introduces a package, point its entry in `packageGuides`
   at the chapter or a specific section, such as `testing#isolation` for
   `testdb`. The API directory and package searches use the same link.
4. Give each fenced example a check in [the walkthrough](web/testdata/tutorial.mjs),
   or in [its blog part](web/testdata/blog.mjs) for a tutorial page.
   Use `chapter(slug, count)` to read the rendered blocks in order.
   The walkthrough rejects an untested chapter or a changed block count.
5. Run `go test -timeout=20m ./...` to check the catalog,
   package directory, links and anchors. Then check the rendered pages.

## Check the pages

Set `GRAIL_PLAYWRIGHT` to the absolute path of your installed
`playwright-core` module. For the light and dark accessibility checks,
set `GRAIL_AXE` to the absolute path of axe-core 4.10.3's `axe.min.js`.
Choose the command for the browser you have installed.

```sh
GRAIL_BROWSER_CHANNEL=chromium go test -count=1 -v ./web -run '^TestBrowsersReading$'
GRAIL_BROWSER_ENGINE=firefox go test -count=1 -v ./web -run '^TestBrowsersReading$'
GRAIL_BROWSER_ENGINE=webkit go test -count=1 -v ./web -run '^TestBrowsersReading$'
```

Each run serves the embedded site on a temporary local port. It visits
every page in the sitemap and checks heading links, keyboard access,
package searches, themes, responsive layouts and syntax highlighting.
The test compares inline code and code blocks with the original HTML.
Chromium also copies each example by keyboard and checks the clipboard.
These checks leave the tutorial commands alone.

## Run the examples

The full Chromium walkthrough runs shell blocks from the guides. Review
them like any executable code. It builds the blog, shop and depot in
separate directories. Allow several minutes for compilation.

```sh
GRAIL_BROWSER_CHANNEL=chromium go test -timeout=20m -count=1 -v ../../tools/verify -run '^TestBrowserTutorial$'
```

Set `GRAIL_TEST_URL` to a dedicated PostgreSQL test server where the
role can create databases to run the PostgreSQL examples alongside
SQLite. Set `GRAIL_RAILS_ROOT` to a Rails checkout to exercise its
JavaScript client alongside the shop's native WebSocket example.

## Write a blog post

Use the same Markdown format in `web/content/blog`. Put the slug first
in `articles` in [web/catalog.go](web/catalog.go). Link to the tested
guide for runnable code. Posts have permanent URLs and appear in the
sitemap. Guide navigation and search stay focused on tutorials.

## Publish to GitHub Pages

[The Pages workflow](../../.github/workflows/pages.yml) tests and exports
the site on each push to `main`. In the repository's Pages settings, choose
GitHub Actions as the source and set the custom domain to `go-grail.dev`.
Links and search expect the site at the root of the domain.

To preview the export from this directory, use a new output directory.
The exporter refuses to overwrite an existing directory so removed pages
cannot survive a rebuild.

```sh
out=$(mktemp -d)
go run . -export "$out/public"
python3 -m http.server 4000 --bind 127.0.0.1 --directory "$out/public"
```

## Run a build

Build with `go build -o guides .`. The binary embeds the content, views
and assets. Launch it with `GRAIL_ADDR=127.0.0.1:3000 ./guides` behind
a TLS proxy. In production set `GRAIL_ENV=production`, `GRAIL_ALLOWED_HOSTS`
to the public host names and `GRAIL_TRUSTED_PROXIES` to the proxy CIDRs.
Leave development reload disabled. Check `/up` for health and
`/sitemap.xml` for the canonical page list. The binary needs no database.
It renders the catalog once at startup. Pages can be cached for a minute.
The authoring directory is trusted source.

The bundled highlight.js module shares the [license](HIGHLIGHT-LICENSE)
and build used in Campfire.
