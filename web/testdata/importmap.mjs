import assert from "node:assert/strict"
import {launchBrowser} from "../../internal/testcases/browser.mjs"

const browser = await launchBrowser()
try {
  const page = await browser.newPage()
  page.setDefaultTimeout(10000)
  const requested = [], errors = []
  page.on("request", request => requested.push(new URL(request.url()).pathname))
  page.on("pageerror", error => errors.push(error.message))
  await page.goto(process.argv[2])
  await page.waitForFunction(() => window.started && window.same !== undefined)
  // Stimulus reads the controller, target, action and JSON values.
  const name = page.locator("b")
  await assert.doesNotReject(async () => {
    while (await name.textContent() !== "3<a>") {
      await page.getByRole("button", {name: "Go"}).click()
      await page.waitForTimeout(20)
    }
  })
  await page.locator("i", {hasText: "menu"}).waitFor()
  // A relative import and a pinned name must give one copy of the module.
  assert.deepEqual(await page.evaluate(() => [window.started, window.loaded, window.same]), [1, 1, true])
  // The map's hash must not admit any other inline script.
  assert.equal(await page.evaluate(() => window.injected), undefined)
  const scripts = requested.filter(path => path.startsWith("/assets/"))
  assert.equal(scripts.length, 8, scripts.join("\n"))
  for (const path of scripts) assert.match(path, /-[0-9a-f]{64}\.js$/)
  assert.deepEqual(errors, [])
} finally {
  await browser.close()
}
