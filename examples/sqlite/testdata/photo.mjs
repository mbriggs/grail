import assert from "node:assert/strict"
import {createRequire} from "node:module"

const {chromium} = createRequire(import.meta.url)(process.env.GRAIL_PLAYWRIGHT)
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
  await page.goto(process.argv[2] + "/products/1/photo")
  await page.getByLabel("Name").fill("Green tea")
  await page.getByLabel("Photo").setInputFiles({
    name: "tea.png", mimeType: "image/png", buffer: Buffer.from(process.argv[3], "base64")
  })
  await page.getByRole("button", {name: "Save"}).click()
  await page.waitForURL("**/photos/*")
  assert.deepEqual(events.map(([method, status]) => [method, status]), [["POST", 200], ["PUT", 204], ["POST", 303]])
  assert.match(JSON.parse(events[0][2]).blob.checksum, /^sha256:/)
  assert.ok(new URLSearchParams(events[2][2]).get("photo"))
  assert.equal(await page.locator("img").evaluate(img => img.naturalWidth), 256)
} finally {
  await browser.close()
}
