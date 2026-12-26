import assert from "node:assert/strict"
import {launchBrowser} from "../../internal/testcases/browser.mjs"

const base = process.argv[2]
const browser = await launchBrowser()
const errors = []
try {
  const context = await browser.newContext({ignoreHTTPSErrors: true})
  await context.addCookies([{name: "viewer", value: "ann", url: base}])
  const page = await context.newPage()
  page.setDefaultTimeout(10000)
  page.on("pageerror", error => errors.push(error.message))
  let fetches = 0
  page.on("request", request => { if (request.headers()["turbo-frame"] === "progress") fetches++ })
  const change = async state => {
    const response = await context.request.post(base + "/test/state", {form: {state}})
    assert.equal(response.status(), 200, await response.text())
  }
  const shows = text => page.getByRole("status").filter({hasText: text}).waitFor()
  const connected = () => page.locator("turbo-cable-stream-source[connected]").waitFor({state: "attached"})
  const wait = ms => new Promise(resolve => setTimeout(resolve, ms))

  // A reader opens the menu before the first fetch. Nothing they did is undone.
  let release
  const held = new Promise(resolve => { release = resolve })
  await page.route("**/live-*.js", async route => { await held; await route.continue() })
  await page.goto(base + "/progress", {waitUntil: "commit"})
  await page.locator("summary").click()
  await page.evaluate(() => { document.querySelector("[role=status]").mark = true })
  await change("1 done")
  release()
  await shows("1 done")
  await page.getByRole("button", {name: "Retry"}).focus()
  await change("2 done")
  await shows("2 done")
  assert.deepEqual(await page.evaluate(() => [
    document.querySelector("details").open, document.querySelector("[role=status]").mark, document.activeElement.textContent,
  ]), [true, true, "Retry"])

  // Changes arrive faster than a response. They must not keep canceling it.
  await wait(300)
  fetches = 0
  let slow = true
  await page.route("**/progress", async route => {
    if (slow) await wait(400)
    await route.continue().catch(() => {})
  })
  let busy = true
  const flood = (async () => { for (let i = 3; busy; i++) { await change(i + " done"); await wait(40) } })()
  await page.waitForFunction(() => Number.parseInt(document.querySelector("[role=status]").textContent) >= 3)
  busy = false
  await flood
  await change("last")
  await shows("last")
  slow = false
  await wait(700)
  const settled = fetches
  await wait(500)
  assert.equal(fetches, settled)
  assert.ok(settled <= 8, "fetched " + settled + " times")

  // A server that is restarting leaves the page as it was.
  const refused = page.waitForResponse(response => response.status() === 503)
  await change("down")
  await refused
  await wait(200)
  await shows("last")
  await change("back")
  await shows("back")

  // A response whose body is still arriving isn't canceled by the next change.
  const begun = page.waitForResponse(response => response.request().headers()["turbo-frame"] === "progress")
  await change("slow 1")
  await begun
  await change("slow 2")
  await shows("slow 2")
  assert.deepEqual(errors, [])
  await change("1 done")
  await shows("1 done")

  // When the work is done, each reader goes where the page leads.
  await change("done")
  await page.waitForURL(base + "/done")

  // Losing access shows the refusal instead of the old page.
  await change("0 done")
  await page.goto(base + "/progress")
  await connected()
  const denied = page.waitForResponse(response => response.status() === 403 && response.request().isNavigationRequest())
  await context.request.post(base + "/test/remove", {form: {viewer: "ann"}})
  await change("1 done")
  await denied
  assert.deepEqual(errors, [])
} finally {
  await browser.close()
}
