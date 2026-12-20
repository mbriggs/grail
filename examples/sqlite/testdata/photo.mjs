import assert from "node:assert/strict"
import {readFileSync} from "node:fs"
import {createRequire} from "node:module"

const {chromium} = createRequire(import.meta.url)(process.env.GRAIL_PLAYWRIGHT)
const editor = new URL("/products/1/photo", process.env.GRAIL_SHOP_URL).href
const photo = readFileSync(0)
const browser = await chromium.launch({channel: process.env.GRAIL_BROWSER_CHANNEL || "chrome"})
try {
  const page = await browser.newPage()
  page.setDefaultTimeout(7000)
  const events = []
  page.on("response", res => {
    const req = res.request()
    if (req.method() !== "GET") events.push([req.method(), res.status(), req.postData()])
  })
  page.on("dialog", async dialog => {
    console.error(dialog.message())
    await dialog.dismiss()
  })
  await page.goto(editor)
  await page.getByLabel("Name").fill("Green tea")
  await page.getByLabel("Caption").fill("Green <tea> & cake")
  await page.getByLabel("Photo").setInputFiles({
    name: "tea.png", mimeType: "image/png", buffer: photo
  })
  await page.getByRole("button", {name: "Save"}).click()
  await page.waitForURL("**/photos/*")
  assert.deepEqual(events.map(([method, status]) => [method, status]), [["POST", 200], ["PUT", 204], ["POST", 303]])
  assert.match(JSON.parse(events[0][2]).blob.checksum, /^sha256:/)
  assert.ok(new URLSearchParams(events[2][2]).get("photo"))
  assert.equal(await page.locator("img").evaluate(img => img.naturalWidth), 256)
  const preview = page.url()
  await page.goto(editor)
  const caption = page.locator("figcaption")
  assert.equal(await caption.innerText(), "Green <tea> & cake")
  assert.equal(await page.locator("figure img").getAttribute("alt"), "tea.png")
  await page.getByLabel("Caption").fill("  ")
  await Promise.all([page.waitForNavigation(), page.getByRole("button", {name: "Save"}).click()])
  assert.equal(await caption.innerText(), "tea.png")
  await page.getByLabel("Caption").fill("New label")
  await Promise.all([page.waitForNavigation(), page.getByRole("button", {name: "Save"}).click()])
  assert.equal(await caption.innerText(), "New label")
  assert.equal((await page.request.get(preview)).status(), 200)
  assert.deepEqual(events.slice(3).map(([method, status]) => [method, status]), [["POST", 303], ["POST", 303]])
  await Promise.all([page.waitForNavigation(), page.getByRole("button", {name: "Remove photo"}).click()])
  assert.equal(await page.locator("figure").count(), 0)
  assert.equal((await page.request.get(preview)).status(), 404)
  const removed = new URLSearchParams(events.at(-1)[2])
  assert.equal(removed.get("product[photo_attributes][_destroy]"), "1")
  assert.equal(removed.has("product[photo_attributes][id]"), false)
} finally {
  await browser.close()
}
