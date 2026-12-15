import assert from "node:assert/strict"
import {readFileSync, writeFileSync} from "node:fs"
import {createRequire} from "node:module"

const {chromium} = createRequire(import.meta.url)(process.env.GRAIL_PLAYWRIGHT)
const [url, file] = process.argv.slice(2)
const original = readFileSync(file, "utf8")
const browser = await chromium.launch({channel: process.env.GRAIL_BROWSER_CHANNEL || "chrome"})
try {
  const page = await browser.newPage()
  await page.route("**/*", route => route.request().isNavigationRequest() ? route.continue() : route.abort())
  async function edit(expr, status, expected) {
    const source = original.replace("{{ data.Room.Name }}", expr)
    const start = performance.now()
    writeFileSync(file, source)
    const response = await page.goto(url, {waitUntil: "domcontentloaded"})
    const heading = await page.locator(".room-title h1").textContent()
    const elapsed = performance.now() - start
    assert.equal(response.status(), status)
    assert.equal(heading, expected)
    assert.equal(await page.locator(".room-title h1 *").count(), 0)
    assert.equal(await page.locator("#timeline > article").count(), 40)
    return elapsed.toFixed(2)
  }
  await edit("{{ data.Room.Name }}", 200, "All")
  for (let i = 1; i <= 5; i++) {
    const literal = await edit(`Room ${i}`, 200, `Room ${i}`)
    const field = await edit(`${i} {{ data.Name }}`, 200, `${i} A <B>`)
    const rejected = await edit("{{ data.NoSuchField }}", 422, `${i} A <B>`)
    const recovery = await edit(`${i} {{ data.Room.Name }}`, 200, `${i} All`)
    console.log("literal, field, rejected, recovered (ms)", literal, field, rejected, recovery)
  }
} finally {
  await browser.close()
}
