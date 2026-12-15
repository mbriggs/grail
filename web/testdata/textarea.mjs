import assert from "node:assert/strict"
import {createRequire} from "node:module"

const {chromium} = createRequire(import.meta.url)(process.env.GRAIL_PLAYWRIGHT)
const browser = await chromium.launch({channel: process.env.GRAIL_BROWSER_CHANNEL || "chrome"})
try {
  const page = await browser.newPage()
  page.setDefaultTimeout(5000)
  await page.goto(process.argv[2] + "/notes/7/edit")
  const body = page.getByRole("textbox", {name: "Body"})
  assert.equal(await body.inputValue(), "\noriginal")
  const raw = "\n\n茶 & </textarea><script>bad()</script>\n"
  await body.fill(raw)
  const [rejected] = await Promise.all([page.waitForNavigation(), page.click("button")])
  assert.equal(rejected.status(), 422)
  assert.equal(new URL(rejected.url()).pathname, "/notes/7")
  const data = new URLSearchParams(rejected.request().postData())
  assert.deepEqual(data.getAll("_method"), ["PATCH"])
  assert.equal(data.getAll("authenticity_token").length, 1)
  assert.equal(data.get("note[body]"), raw.replaceAll("\n", "\r\n"))
  assert.equal(await body.inputValue(), raw)
  assert.equal(await body.getAttribute("aria-invalid"), "true")
  assert.equal(await page.locator("#" + await body.getAttribute("aria-describedby")).textContent(), "Try again.")
  assert.equal(await page.locator("script").count(), 0)
  await body.fill("corrected\ntext")
  const saved = page.waitForResponse(r => r.request().method() === "POST")
  await page.click("button")
  assert.equal((await saved).status(), 204)
} finally {
  await browser.close()
}
