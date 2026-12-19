import assert from "node:assert/strict"
import {launch} from "../../testdata/browser.mjs"

const url = process.argv[2] + "/first_run?from=restart"
const browser = await launch()
try {
  const page = await browser.newPage({viewport:{width:390,height:844},reducedMotion:"reduce"})
  // Only the first request hits the gateway while the application is down.
  await page.route(url, route => route.fulfill({
    status:502, path:"../public/502.html", contentType:"text/html",
    headers:{"Cache-Control":"no-store","Content-Security-Policy":"script-src 'none'"}
  }), {times:1})
  const start = performance.now()
  const first = await page.goto(url)
  assert.equal(first.status(),502)
  assert.equal(await page.title(),"Starting Campfire…")
  assert.equal((await page.locator("svg").boundingBox()).width,390)
  assert.equal(await page.evaluate(() => document.getAnimations().length),0)
  assert.ok(await page.evaluate(() => document.documentElement.scrollWidth <= innerWidth))
  const retry = await page.waitForResponse(url,{timeout:16000})
  assert.ok(performance.now() - start >= 9000,"retried too early")
  assert.equal(retry.request().method(),"GET")
  assert.equal(retry.status(),200)
  await page.getByText("Set up Campfire",{exact:true}).first().waitFor()
} finally {
  await browser.close()
}
