import assert from "node:assert/strict"
import {createRequire} from "node:module"

const {chromium} = createRequire(import.meta.url)(process.env.GRAIL_PLAYWRIGHT)
const browser = await chromium.launch({channel: process.env.GRAIL_BROWSER_CHANNEL || "chrome"})
try {
  const page = await browser.newPage()
  page.setDefaultTimeout(5000)
  await page.goto(process.argv[2])
  const aisle = page.getByLabel("Aisle")
  const stock = page.getByLabel("Inventory count")
  const save = async status => {
    const response = page.waitForResponse(r => r.request().method() === "POST")
    await page.getByRole("button", {name: "Save"}).click()
    assert.equal((await response).status(), status)
    await page.waitForLoadState()
  }
  await stock.fill("7x")
  await aisle.nth(0).fill("")
  await aisle.nth(1).fill("A & <B>")
  await page.getByLabel("Remove").nth(1).check()
  await save(422)
  assert.equal(await stock.inputValue(), "7x")
  assert.equal(await aisle.nth(1).inputValue(), "A & <B>")
  assert.equal(await aisle.nth(0).getAttribute("aria-invalid"), "true")
  assert.equal(await aisle.nth(1).getAttribute("aria-invalid"), null)
  assert.ok(await page.getByLabel("Remove").nth(1).isChecked())
  await stock.fill("7")
  await aisle.nth(0).fill("Upper")
  await save(303)
  assert.deepEqual(await aisle.evaluateAll(inputs => inputs.map(i => i.value)), ["Upper", "A & <B>", ""])
  assert.equal(await stock.inputValue(), "7")
  assert.equal(await page.locator('input[name="product[lock_version]"]').inputValue(), "1")
} finally {
  await browser.close()
}
