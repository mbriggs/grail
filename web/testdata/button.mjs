import assert from "node:assert/strict"
import {createRequire} from "node:module"

const {chromium} = createRequire(import.meta.url)(process.env.GRAIL_PLAYWRIGHT)
const browser = await chromium.launch({channel: process.env.GRAIL_BROWSER_CHANNEL || "chrome"})
try {
  const [base, ...rejected] = process.argv.slice(2)
  const page = await browser.newPage({extraHTTPHeaders: {
    "X-Forwarded-Host": "shop.test", "X-Forwarded-Proto": "https", "X-Forwarded-For": "192.0.2.10"
  }})
  await page.route("**/*", route => new URL(route.request().url()).origin === base ? route.continue() : route.abort())
  const path = "/rooms/1/messages/2/boosts/3?from=%2Froom&n=1"
  const list = base + "/?to=" + encodeURIComponent(path)
  await page.goto(list)
  for (const target of rejected) {
    const result = await page.evaluate(async url => {
      const response = await fetch(url)
      return [response.status, await response.text()]
    }, list + "&to=" + target)
    assert.deepEqual(result, [400, "invalid action\n"], target)
  }
  const button = page.getByRole("button", {name: "Delete this boost", exact: true})
  assert.equal(await button.evaluate(b => b.form.action), base + path)
  const [response] = await Promise.all([page.waitForResponse(base + path), button.click()])
  assert.equal(response.status(), 200)
  assert.equal(response.request().method(), "POST")
  const body = new URLSearchParams(response.request().postData())
  assert.deepEqual(body.getAll("_method"), ["DELETE"])
  assert.equal(body.getAll("authenticity_token").length, 1)
  assert.equal(await response.text(), path)
} finally {
  await browser.close()
}
