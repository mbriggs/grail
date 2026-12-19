# Ship a stylesheet with the server

Change a stylesheet without asking readers to clear their browser cache. Follow the CSS that styles this page from a file in the checkout to the response in your browser.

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

Only regular files directly inside `assets` are served. Dotfiles and subdirectories are skipped. Keep private uploads and configuration elsewhere. Register the snapshot on the public mux outside session and form middleware.

```go
mux.Handle("GET /assets/{name}", assets)
```

## Link the stylesheet {#layout}

The site gives each layout the same asset snapshot. This method turns a logical filename into a URL containing a hash of the file contents. A typo returns an error during rendering.

```go
func (l *layout) Asset(name string) (string, error) { return l.Assets.Path(name) }
```

Open `views/layouts/site.html.grail` and find the stylesheet in the head.

```html
<link rel="stylesheet" href="{{ view.Asset("site.css") }}">
```

The browser requests a path like `/assets/site-….css`. Identical bytes keep the same URL. You can cache that response for a year. The logical path `/assets/site.css` is also available, but the browser must revalidate it before reuse.

## Verify the response {#inspect}

Open this page’s browser console. Read the actual URL from the document and compare the two policies.

```javascript
const sheet = document.querySelector('link[rel="stylesheet"]')
for (const url of [sheet.href, "/assets/site.css"]) {
    const response = await fetch(url)
    console.log(response.url, response.headers.get("Cache-Control"))
}
```

To see a revision change, run the [Guides application](/examples) locally with `GRAIL_RELOAD_VIEWS=1 go run .` from `examples/guides`. Change a color in the CSS, reload this page and compare the link. Restore your edit afterward. A production binary needs a rebuild.

## Plan a deployment {#deploy}

Grail leaves imports inside JavaScript and CSS as you wrote them. For example, the search and highlighting script imports `./highlight.min.js` using its logical path. Use [Assets.Version](https://pkg.go.dev/github.com/mbriggs/grail/web#Assets.Version) when a page needs a revision covering the entire snapshot.

A newly built server only knows its own files. During a rolling deployment, an older page can request a fingerprint that the new server no longer has. Keep previous fingerprinted assets available through your static host for the lifetime of those pages or coordinate the rollout so readers can finish loading the old version.
