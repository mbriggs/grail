import assert from "node:assert/strict"
import {launchBrowser} from "../../internal/testcases/browser.mjs"

const base = process.argv[2]
const browser = await launchBrowser()
const errors = []

async function open(viewer) {
  const context = await browser.newContext({ignoreHTTPSErrors: true})
  await context.addCookies([{name: "viewer", value: viewer, url: base}])
  const page = await context.newPage()
  page.setDefaultTimeout(10000)
  // The frame stops being busy when a response arrives, before Turbo draws it.
  await page.addInitScript(() => {
    window.drawing = 0
    addEventListener("turbo:before-fetch-response", ({target}) => { if (target.matches("turbo-frame, form[data-turbo-frame]")) window.drawing++ })
    addEventListener("turbo:frame-load", () => window.drawing--)
  })
  page.sockets = 0
  page.on("websocket", () => page.sockets++)
  page.on("pageerror", error => errors.push(error.message))
  page.on("console", message => { if (message.type() === "error" && !message.location().url.endsWith("/favicon.ico") && !/422|403/.test(message.text())) errors.push(message.text()) })
  return page
}
async function post(path, form) {
  const response = await admin.request.post(base + path, {form})
  assert.equal(response.status(), 200, await response.text())
}
const row = (page, text) => page.locator("li", {hasText: text})
const connected = page => page.locator("turbo-cable-stream-source[connected]").waitFor({state: "attached"})
const quiet = page => page.waitForFunction(() => {
  const frame = document.querySelector("#reviews")
  return !frame.hasAttribute("busy") && !window.drawing
})

const admin = await open("ann")
try {
  const ann = await open("ann"), bob = await open("bob")

  // This change commits after the page renders and before it subscribes.
  let release
  const held = new Promise(resolve => { release = resolve })
  await ann.route("**/live-*.js", async route => { await held; await route.continue() })
  await ann.goto(base + "/reviews", {waitUntil: "commit"})
  await ann.locator("#list").waitFor({state: "attached"})
  await post("/test/add", {text: "gap"})
  assert.equal(await row(ann, "gap").count(), 0)
  release()
  await row(ann, "gap").waitFor()
  await quiet(ann)

  // Both visitors see a change once.
  await bob.goto(base + "/reviews")
  await connected(bob)
  await quiet(bob)
  await post("/test/add", {text: "live"})
  for (const page of [ann, bob]) {
    await row(page, "live").waitFor()
    assert.equal(await row(page, "live").count(), 1)
  }

  // A row from a broadcast carries no token. Bob's own token deletes it.
  assert.equal(await row(bob, "live").locator("[name=authenticity_token]").count(), 0)
  const [response] = await Promise.all([
    bob.waitForResponse(r => r.request().method() !== "GET" && r.url().includes("/reviews/")),
    row(bob, "live").getByRole("button", {name: "Delete"}).click(),
  ])
  assert.equal(response.status(), 204)
  for (const page of [ann, bob]) await row(page, "live").waitFor({state: "detached"})

  // Reconnect with a change missed offline. Another arrives during the refetch,
  // whose response is already out of date.
  const socket = (page, action) => page.evaluate(async action => {
    const {cable} = await import("application")
    ;(await cable.getConsumer())[action]()
  }, action)
  await socket(ann, "disconnect")
  await ann.locator("turbo-cable-stream-source:not([connected])").waitFor({state: "attached"})
  await post("/test/add", {text: "offline"})
  let fetches = 0
  await ann.route("**/reviews", async route => {
    const stale = await route.fetch()
    if (++fetches === 1) {
      await post("/test/add", {text: "overlap"})
      await row(ann, "overlap").waitFor()
      // The response has this row, so adding it again must not move it.
      await ann.evaluate(() => {
        const gap = [...document.querySelectorAll("#list li")].find(li => li.textContent.includes("gap"))
        const send = data => document.querySelector("turbo-cable-stream-source").dispatchEvent(new MessageEvent("message", {data}))
        const append = html => send(`<turbo-stream action="append" target="list"><template>${html}</template></turbo-stream>`)
        append(gap.outerHTML.replace("gap", "gap, edited"))
        append(`<li id="brief">brief</li>`)
        send(`<turbo-stream action="remove" target="brief"></turbo-stream>`)
        // Removing a row and adding it back moves it.
        append(`<li id="moved">moved</li>`)
        send(`<turbo-stream action="remove" target="moved"></turbo-stream>`)
        send(`<turbo-stream action="before" target="${gap.id}"><template><li id="moved">moved</li></template></turbo-stream>`)
      })
    }
    await route.fulfill({response: stale})
  })
  await socket(ann, "connect")
  await row(ann, "offline").waitFor()
  await ann.waitForFunction(() => !document.querySelector("#reviews").hasAttribute("busy"))
  await row(ann, "overlap").waitFor()
  assert.equal(await row(ann, "overlap").count(), 1)
  assert.equal(await row(ann, "live").count(), 0)
  assert.equal(fetches, 1)
  await row(ann, "gap, edited").waitFor()
  assert.equal(await row(ann, "brief").count(), 0)
  const order = await ann.locator("#list li").allInnerTexts()
  const place = text => order.findIndex(entry => entry.includes(text))
  assert.ok(place("moved") >= 0 && place("moved") < place("gap"), order.join())
  assert.ok(place("gap") < place("offline") && place("offline") < place("overlap"), order.join())

  // A busy stream can send more during one fetch than the page should keep.
  await socket(ann, "disconnect")
  await ann.locator("turbo-cable-stream-source:not([connected])").waitFor({state: "attached"})
  await ann.unroute("**/reviews")
  fetches = 0
  await ann.route("**/reviews", async route => {
    if (++fetches === 1) {
      await ann.evaluate(() => {
        const source = document.querySelector("turbo-cable-stream-source")
        for (let i = 0; i < 201; i++) source.dispatchEvent(new MessageEvent("message", {data: `<turbo-stream action="append" target="list"><template><li id="flood_${i}">flood</li></template></turbo-stream>`}))
      })
    }
    await route.continue()
  })
  const refetched = ann.waitForResponse(() => fetches === 2)
  await socket(ann, "connect")
  await refetched
  await quiet(ann)
  assert.equal(await row(ann, "flood").count(), 0)

  // Another navigation in the frame can cancel a refetch. The next one works.
  await socket(ann, "disconnect")
  await ann.unroute("**/reviews")
  let cancel
  const canceled = new Promise(resolve => { cancel = resolve })
  await ann.route("**/reviews", async route => { await canceled; await route.abort().catch(() => {}) })
  await Promise.all([ann.waitForRequest("**/reviews"), socket(ann, "connect")])
  await Promise.all([
    ann.waitForResponse("**/reviews?page=2"),
    ann.evaluate(() => { document.querySelector("#reviews").src = "/reviews?page=2" }),
  ])
  await quiet(ann)
  cancel()
  await ann.unroute("**/reviews")
  await socket(ann, "disconnect")
  await post("/test/add", {text: "later"})
  await socket(ann, "connect")
  await row(ann, "later").waitFor()

  // The page reconnects while an earlier response is still being drawn. A change
  // that arrives after the second fetch began must survive both responses.
  await quiet(ann)
  const drawn = Promise.withResolvers()
  fetches = 0
  await ann.exposeFunction("drawn", () => drawn.resolve())
  await ann.route("**/reviews*", async route => {
    const stale = await route.fetch()
    if (++fetches > 1) {
      await ann.evaluate(() => document.querySelector("turbo-cable-stream-source").dispatchEvent(new MessageEvent("message", {
        data: `<turbo-stream action="append" target="list"><template><li id="late">late</li></template></turbo-stream>`,
      })))
      await drawn.promise
    }
    await route.fulfill({response: stale}).catch(() => {}) // A newer fetch may have canceled it.
  })
  await ann.evaluate(() => {
    const stream = document.querySelector("turbo-cable-stream-source")
    const reconnect = () => { stream.removeAttribute("connected"); stream.setAttribute("connected", "") }
    window.draws = 0
    addEventListener("turbo:before-frame-render", reconnect, {once: true})
    addEventListener("turbo:frame-load", () => { window.draws++; window.drawn() })
    reconnect()
  })
  await ann.waitForFunction(() => window.draws === 2)
  assert.equal(await ann.locator("#late").count(), 1)
  await ann.unroute("**/reviews*")

  // A form can load the frame too. Its response is just as old.
  await quiet(ann)
  await ann.route("**/reviews*", async route => {
    const stale = await route.fetch()
    await post("/test/add", {text: "during filter"})
    await row(ann, "during filter").waitFor()
    await route.fulfill({response: stale})
  })
  let before = await ann.evaluate(() => window.draws)
  await ann.getByRole("button", {name: "Filter"}).click()
  await ann.waitForFunction(before => window.draws > before, before)
  assert.equal(await row(ann, "during filter").count(), 1)
  await ann.unroute("**/reviews*")

  // The form's other button loads another frame before this response arrives.
  await quiet(ann)
  let filtered = false
  await ann.route("**/reviews*", async route => {
    if (filtered) return route.fallback()
    filtered = true
    const stale = await route.fetch()
    await post("/test/add", {text: "two frames"})
    await row(ann, "two frames").waitFor()
    await Promise.all([
      ann.waitForRequest(request => request.headers()["turbo-frame"] === "other"),
      ann.getByRole("button", {name: "Other"}).click(),
    ])
    await route.fulfill({response: stale})
  })
  before = await ann.evaluate(() => window.draws)
  await ann.getByRole("button", {name: "Filter"}).click()
  await ann.waitForFunction(before => window.draws >= before + 2, before)
  assert.equal(await row(ann, "two frames").count(), 1)
  await ann.unroute("**/reviews*")

  // A slow draw outlasts a reconnect whose own fetch then fails.
  await quiet(ann)
  let requests = 0
  await ann.route("**/reviews*", route => ++requests === 1 ? route.continue() : route.abort())
  before = await ann.evaluate(() => window.draws)
  const reported = errors.length
  const failed = ann.waitForEvent("requestfailed")
  await ann.evaluate(() => {
    const stream = document.querySelector("turbo-cable-stream-source")
    addEventListener("turbo:before-frame-render", event => {
      event.preventDefault()
      stream.dispatchEvent(new MessageEvent("message", {data: `<turbo-stream action="append" target="list"><template><li id="slow">slow</li></template></turbo-stream>`}))
      stream.setAttribute("connected", "")
      setTimeout(event.detail.resume, 400)
    }, {once: true})
    stream.setAttribute("connected", "")
  })
  await failed
  await ann.waitForFunction(before => window.draws > before, before)
  assert.equal(await ann.locator("#slow").count(), 1)
  assert.equal(requests, 2)
  await ann.waitForTimeout(100)
  errors.length = reported // The browser and Turbo report the failed fetch.
  await ann.unroute("**/reviews*")

  // A rejected form leaves the page on a URL that only accepts writes.
  await Promise.all([bob.waitForNavigation(), bob.getByRole("button", {name: "Save"}).click()])
  await connected(bob)
  await post("/test/add", {text: "after 422"})
  await row(bob, "after 422").waitFor()
  await row(bob, "gap").waitFor()

  // Losing access to one stream tells the page, then shows the refusal.
  const dee = await open("dee")
  await dee.goto(base + "/reviews")
  await connected(dee)
  let rejected = false
  await dee.exposeFunction("rejected", () => { rejected = true })
  await dee.evaluate(() => addEventListener("live:rejected", () => { window.rejected() }))
  await post("/test/remove", {viewer: "dee"})
  await post("/test/add", {text: "members only"})
  await dee.locator("turbo-frame#reviews").waitFor({state: "detached"})
  assert.equal(rejected, true)
  assert.equal(await row(dee, "members only").count(), 0)

  // After sign-out, nothing arrives and the page doesn't reconnect.
  const sockets = bob.sockets
  await post("/test/signout", {viewer: "bob"})
  await post("/test/add", {text: "private"})
  await row(ann, "private").waitFor()
  await bob.locator("turbo-cable-stream-source:not([connected])").waitFor({state: "attached"})
  // The client listens on window, where the browser's own event bubbles to.
  await bob.evaluate(() => {
    document.dispatchEvent(new Event("visibilitychange", {bubbles: true}))
    window.dispatchEvent(new Event("online"))
  })
  await bob.waitForTimeout(500)
  assert.equal(await row(bob, "private").count(), 0)
  assert.equal(bob.sockets, sockets)
  assert.deepEqual(errors, [])
} finally {
  await browser.close()
}
