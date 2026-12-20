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
  await page.goto(origin + "/mail")
  assert.equal(await page.locator("li").count(), 1)
  assert.match(await page.locator("li").textContent(), /Tea & coffee \+ milk/)
  const part = name => page.getByRole("link", {name: name+" for Tea & coffee + milk", exact: true})
  assert.deepEqual(await page.getByRole("link").allTextContents(), ["HTML", "Plain text", "Headers"])
  assert.equal(await part("HTML").count(), 1)
  await page.setViewportSize({width: 320, height: 640})
  assert.ok(await page.evaluate(() => document.documentElement.scrollWidth <= innerWidth))
  for (const name of ["HTML", "Plain text", "Headers"]) {
    assert.ok((await part(name).boundingBox()).height >= 44, name+" tap target")
  }
  await page.keyboard.press("Tab")
  assert.ok(await part("HTML").evaluate(a => a === document.activeElement))
  await page.keyboard.press("Enter")
  await page.waitForURL("**/mail?message=*&part=text/html")
  assert.equal(await page.title(), "Ticket")
  await page.goto(origin + "/mail")
  await part("Plain text").click()
  assert.equal(await page.locator("body").textContent(), "Ticket <img src=/plain>")
  await page.goto(origin + "/mail")
  await part("Headers").click()
  const headers = await page.locator("body").textContent()
  assert.match(headers, /Subject: Private headers/)
  assert.match(headers, /Content-Type: multipart\/mixed/)
  assert.doesNotMatch(headers, /blind@|download.txt|<img/)
} finally {
  await browser.close()
}
