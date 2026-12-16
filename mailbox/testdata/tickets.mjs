import assert from "node:assert/strict"
import {createRequire} from "node:module"

const {chromium} = createRequire(import.meta.url)(process.env.GRAIL_PLAYWRIGHT)
const browser = await chromium.launch({channel: process.env.GRAIL_BROWSER_CHANNEL || "chrome"})
try {
  const [origin, first, second] = process.argv.slice(2)
  const page = await browser.newPage()
  page.setDefaultTimeout(5000)
  // Intercepting requests with page.route would disable the HTTP cache.
  const requests = []
  page.on("request", request => requests.push(request.url()))
  const image = path => origin + path + "/images/photo@shop.test"
  async function open(path, width) {
    requests.length = 0
    const picture = page.waitForResponse(image(path))
    const response = await page.goto(origin + path)
    assert.equal(response.status(), 200)
    for (const part of [response, await picture]) {
      assert.equal(part.headers()["cache-control"], "private, no-store")
    }
    assert.deepEqual(requests, [origin + path, image(path)])
    assert.equal(await page.locator("main").textContent(), "Tea & 茶 <img src=/track>")
    assert.equal(await page.locator("main *:not(br,img)").count(), 0)
    assert.equal(await page.locator("img").evaluate(i => i.naturalWidth), width)
  }
  async function denied(url) {
    const response = await page.goto(url)
    assert.equal(response.status(), 404)
    assert.equal(response.headers()["cache-control"], "private, no-store")
    assert.equal(await page.locator("img").count(), 0)
  }
  await open(first, 1)
  for (const name of ["bad", "download", "absent"]) {
    await denied(image(first).replace("photo@", name + "@"))
  }
  await denied(origin + second)
  await denied(image(second))
  assert.equal((await page.request.post(origin + "/reassign")).status(), 204)
  await open(second, 2)
  // Ask for the old URL as a subresource again in the same browser context.
  const revoked = page.waitForResponse(image(first))
  assert.equal(await page.evaluate(async src => {
    const img = new Image()
    img.src = src
    return img.decode().then(() => true, () => false)
  }, image(first)), false)
  assert.equal((await revoked).status(), 404)
  await denied(image(first))
  await denied(origin + first)
} finally {
  await browser.close()
}
