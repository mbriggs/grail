# Ship a stylesheet with the server

Change one color in the shop’s stylesheet. How does a browser that cached the old file for a year know to fetch the new one?

Your generated shop already links `web/assets/app.css` from its layout. Add public files beside it and refresh. `bin/grail server` rebuilds them into the app. The public mux in `web/routes.go` serves them without setting a form cookie.

The HTML points to a different URL after the edit. The Guides site works the same way. Follow its stylesheet from the Go binary to the browser to see how Grail builds that URL, then try it on your shop.

## Find the file {#source}

Start in `examples/guides/web` in the Grail checkout. Open `assets/site.css` and `routes.go`. The site embeds the same public assets, templates and Markdown that it reads from disk in development.

```go
//go:embed all:views assets content
var source embed.FS
```

The site passes the selected filesystem to `build`. Load the public files once when building the handler.

```go
assets, err := web.LoadAssets(files, "assets")
if err != nil {
	return nil, err
}
```

Grail loads the regular files in `assets` and its subdirectories. It skips names that start with a dot. Keep private uploads and configuration elsewhere. A route ending in `{name}` serves only the files directly inside `assets`. The shop uses `{name...}`, which also serves files in folders such as `assets/controllers`. The handler registers the snapshot from the rendered site on the public mux.

```go
mux.Handle("GET /assets/{name}", site.assets)
```

Open the shop in a fresh browser and inspect the first GET. [App.Handler](https://pkg.go.dev/github.com/mbriggs/grail/web#App.Handler) sets a cookie for form protection before anyone signs in. A stylesheet needs no cookie. In a shop with both kinds of routes, register `/assets/` on the outer mux and send the browser routes through `App.Handler`. The Guides site only serves public pages and files.

## Link the stylesheet {#layout}

The site gives the snapshot to the layout’s template helpers. `StylesheetLinkTag` looks up the file there and writes the link. An unknown filename returns an error when the template renders.

Open `views/layouts/site.html.grail` and find the stylesheet in the head.

```grail
{{ StylesheetLinkTag("site.css") }}
```

Grail inserts the first 24 digits of the file’s SHA-256 digest before the extension. Each URL has a different job.

| URL | When to use it | What the browser can do |
| --- | --- | --- |
| `/assets/site-….css` with the digest | Link from a template you render | Reuse the file for a year without checking for changes. |
| `/assets/site.css` | Refer to a stable name from another static file | Keep a copy and check with the server before reusing it. |

## Verify the response {#inspect}

Run `bin/grail server`, open the shop and then the browser console. Read the actual URL from the document and compare the two policies.

```javascript
const sheet = document.querySelector('link[rel="stylesheet"]')
for (const url of [sheet.href, "/assets/app.css"]) {
    const response = await fetch(url)
    console.log(response.url, response.headers.get("Cache-Control"))
}
```

Look for `immutable` on the first response and `no-cache` on the second. The browser learns about a new stylesheet when it fetches fresh HTML. If you cache the whole page, [include the asset revision in its ETag](/guides/cards#sharing).

To see a revision change, edit a color in `web/assets/app.css`, reload the page and run the exercise again. The digest should change. Restore your edit afterward. A production binary needs a rebuild.

These headers come from the Go server. If another host serves your files, such as GitHub Pages for this site, set the cache policy there.

## Plan a deployment {#deploy}

Grail leaves imports inside JavaScript and CSS as you wrote them. On this site, `site.js` imports `./syntax.js` by its logical path. The browser checks for changes to that file separately. An [import map](https://pkg.go.dev/github.com/mbriggs/grail/web#Importmap) gives imported modules fingerprinted URLs too, and `bin/grail generate javascript` sets one up. Use [Assets.Version](https://pkg.go.dev/github.com/mbriggs/grail/web#Assets.Version) when a page needs a revision covering the entire snapshot.

A newly built server only knows its own files, and an older Grail only knows its own longer fingerprints. During a rolling deployment, an older page can request a fingerprint that the new server no longer has. Keep previous fingerprinted assets available through your static host for the lifetime of those pages or coordinate the rollout so readers can finish loading the old version.
