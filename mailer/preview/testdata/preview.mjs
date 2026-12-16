import assert from "node:assert/strict"
import {createRequire} from "node:module"

const {chromium} = createRequire(import.meta.url)(process.env.GRAIL_PLAYWRIGHT)
const browser = await chromium.launch({channel: process.env.GRAIL_BROWSER_CHANNEL || "chrome"})
try {
  const origin = process.argv[2]
  const page = await browser.newPage()
  page.setDefaultTimeout(5000)
  const response = await page.goto(origin + "/ticket")
  assert.equal(response.status(), 200)
  assert.equal(response.headers()["cache-control"], "private, no-store")
  assert.deepEqual(await page.locator("img").evaluateAll(nodes => nodes.map(n => n.naturalWidth)), [1, 1, 0, 0, 0])
  assert.equal(await page.title(), "Ticket")
  assert.ok(!(await page.content()).includes("blind@desk.test"))
  assert.equal(await page.locator("p").textContent(), 'src="cid:pixel@desk.test"')
  const plain = await page.goto(origin + "/ticket?part=text/plain")
  assert.match(plain.headers()["content-type"], /^text\/plain/)
  assert.equal(await plain.text(), "Ticket <img src=/plain>")
  assert.equal(await page.locator("img").count(), 0)
} finally {
  await browser.close()
}
