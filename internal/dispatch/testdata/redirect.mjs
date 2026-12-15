import assert from "node:assert/strict"
import {createRequire} from "node:module"

const {chromium} = createRequire(import.meta.url)(process.env.GRAIL_PLAYWRIGHT)
const browser = await chromium.launch({channel: process.env.GRAIL_BROWSER_CHANNEL || "chrome"})
try {
  const base = process.argv[2]
  const page = await browser.newPage({extraHTTPHeaders: {
    "X-Forwarded-Host": "shop.test", "X-Forwarded-Proto": "https", "X-Forwarded-For": "192.0.2.10"
  }})
  await page.route("**/*", route => new URL(route.request().url()).origin === base ? route.continue() : route.abort())
  await page.goto(base)
  for (const method of ["POST", "DELETE"]) {
    for (const legacy of [false, true]) {
      const result = await page.evaluate(async ({method, legacy}) => {
        const response = await fetch("/go?to=/arrived" + (legacy ? "&legacy" : ""), {method})
        return [response.redirected, await response.text()]
      }, {method, legacy})
      assert.deepEqual(result, [true, legacy && method === "DELETE" ? "DELETE" : "GET"])
    }
  }
  for (const target of process.argv[3].split("&")) {
    const result = await page.evaluate(async target => {
      const response = await fetch("/go?to=" + target, {method: "POST"})
      return [response.status, response.redirected, response.headers.has("X-Test")]
    }, target)
    assert.deepEqual(result, [400, false, false], target)
  }
} finally {
  await browser.close()
}
