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
  for (const path of ["/go", "/staged"]) {
    for (const method of ["POST", "DELETE"]) {
      for (const found of [false, true]) {
        const result = await page.evaluate(async ({path, method, found}) => {
          const response = await fetch(path + "?to=/arrived" + (found ? "&found" : ""), {method})
          return [response.redirected, await response.text()]
        }, {path, method, found})
        assert.deepEqual(result, [true, found && method === "DELETE" ? "DELETE" : "GET"])
      }
    }
    for (const target of process.argv[3].split("&")) {
      const result = await page.evaluate(async ({path, target}) => {
        const response = await fetch(path + "?to=" + target, {method: "POST"})
        return [response.status, response.redirected, response.headers.has("X-Test")]
      }, {path, target})
      assert.deepEqual(result, [400, false, false], target)
    }
  }
} finally {
  await browser.close()
}
