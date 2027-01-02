# Assets and JavaScript

Serve styles, pictures and scripts from your program, without Node or a build step.

## Add a file {#files}

Put it in `web/assets` and use it by name.

```grail
{{ StylesheetLinkTag("app.css") }}
{{ ImageTag("heron.jpg", alt: "A grey heron", width: 640, height: 427) }}
{{ FaviconLinkTag("icon.png") }}
{{ VideoTag("lake.mp4", controls: true) }}
<a href="{{ AssetPath("price-list.pdf") }}">Price list</a>
```

A name that doesn’t exist is an error, not a broken picture. So is a picture without `alt`. If it’s only decoration, write `decorative: true`. While you develop, changes show up when you reload. In production the files are part of the program, so there’s nothing else to copy.

Everything in `web/assets` is public, except files whose names start with a dot. Never serve visitors’ uploads from here, because the browser may run scripts from this address. [Files](/guides/files) shows where they go.

## Let browsers keep files {#caching}

The helpers add a fingerprint to each name, such as `/assets/app-3f9c….css`. It’s worked out from the content. So browsers may keep the file for a year, and a change gets a new name that they haven’t seen.

The plain name, `/assets/app.css`, works too. Browsers then ask each time whether the file has changed. Use a helper wherever you can, and the plain name where you can’t, such as `url("/assets/lake.jpg")` in a CSS file.

A new version only knows its own fingerprints. Somebody with an old page open gets a 404 if that page then asks for a file that has changed, such as a script it loads late. Reloading the page helps. If that’s not good enough, keep the old files on a static host for a while.

## Style your pages {#css}

`web/assets/app.css` is the stylesheet of a new application, and the layout links to it. Plain CSS has variables, nesting and layers today, so many applications need nothing more. To use a tool such as Tailwind, run it yourself and let it write into `web/assets`. Grail doesn’t run it for you.

A bigger application can have several stylesheets. Link the shared one in the layout, and others from a [section](/guides/pages#layout) that only some pages fill.

If you rename a class in a template, its styles stay behind, and the browser says nothing. `grail lint` finds classes that your application no longer mentions, and variables that nothing sets. If a class comes from elsewhere, such as a map library, write `/* grail:ignore unused-class The map library writes this. */` above its rule.

## Add scripts {#scripts}

A new application sends no JavaScript. This command adds Turbo and Stimulus, and connects them to your layout.

```bash
grail generate javascript
```

`ImportmapTags()` in the layout loads `web/assets/application.js`, where your own scripts begin. They’re ordinary modules, and the browser loads them as they are. An import map gives each one a short name.

```go
var pins = web.Pins{
	// …
	"confetti": "vendor/confetti.js",
}
```

The names are in `web/importmap.go`. Keep the ones that the command wrote. A file name that ends in a slash covers a folder. Scripts can now write `import confetti from "confetti"`.

Every page preloads all pinned files. For something large that few pages need, don’t pin it. Import it by address when it’s needed, and it still gets its fingerprint.

```js
const { default: confetti } = await import("/assets/vendor/confetti.js")
```

## Use a library {#libraries}

Download the library’s browser module and save it in `web/assets/vendor`. Look for a file that ends in `.min.js` or `.mjs` and contains `export`. Then pin it. Your application doesn’t depend on someone else’s server, and nothing changes until you change it.

Packages made for a bundler import others by name. Each of those needs a pin too. If there are many, bundle them into one file first and save that.

## Add behavior with Stimulus {#stimulus}

Stimulus connects a small script to HTML. This one counts letters. It’s in `web/assets/controllers/counter_controller.js`, where `grail generate stimulus counter` puts an empty one.

```js
import { Controller } from "@hotwired/stimulus"

export default class extends Controller {
  static targets = ["text", "count"]
  static values = { limit: Number }

  connect() {
    this.update()
  }

  update() {
    const left = this.limitValue - [...this.textTarget.value].length
    this.countTarget.textContent = `${left} characters left`
  }
}
```

The HTML says where it applies, and with which settings.

```grail
<div data-controller="counter" data-counter-limit-value="200">
	{{ f.Row("body", data: {counter_target: "text", action: "input->counter#update"}) }}
	<p data-counter-target="count"></p>
</div>
```

`connect` runs each time this HTML appears, also when [Turbo brings it in later](/guides/updates). `disconnect` runs when it goes away. Stop timers and remove listeners there. A file named `line_item_controller.js` is `line-item` in HTML.

Write the page so that it works without the script, and let the script make it nicer. The form above still sends, and the server still has to check the limit.

## Choose how far Turbo goes {#turbo}

Turbo can also take over every link and form, and swap the page without a full load. Grail turns that off at first, in `application.js`.

```js
Turbo.session.drive = false
```

Remove the line and pages change faster, but scripts that run once on load no longer run for each page. Stimulus controllers do. In your own scripts, write `import { Turbo } from "application"`. Importing Turbo directly turns this mode back on. With the line, Turbo only works in [frames and streams](/guides/updates).

## Call your server from a script {#fetch}

A request that changes something needs the page’s form token. `{{ CSRFMetaTags() }}` in the head of the layout supplies it. `grail generate live` adds that line, and otherwise you add it yourself.

```js
await fetch("/posts/7/star", {
  method: "POST",
  headers: { "X-CSRF-Token": document.querySelector("meta[name=csrf-token]").content },
})
```

To send and receive JSON, use [`web.ReadJSON` and `web.RenderJSON`](/guides/controllers#answer).

## Know what the browser refuses {#policy}

Grail sends a policy with each page. The browser then only runs scripts from `/assets/`, and none at all before you’ve run `grail generate javascript`. Code in an `onclick` or in a `<script>` on the page doesn’t run, because that’s how an attacker’s text would get in. The browser’s console names what it refused.

To load a script from another site, such as a payment form, add its address to `Scripts` in `web/routes.go`. Name a folder on that site and end it with a slash, since it covers everything below. Grail doesn’t accept a whole site.

```go
Scripts: &web.ScriptPolicy{Scripts: []string{"/assets/", "https://js.stripe.com/v3/"}, Importmap: app.Importmap},
```

Only add sites you’d trust with everything on the page, because that’s what their script can read.

Next, see what [Turbo](/guides/updates) can do before you write a script.
