import assert from "node:assert/strict"
import {createRequire} from "node:module"

const {chromium} = createRequire(import.meta.url)(process.env.GRAIL_PLAYWRIGHT)
const browser = await chromium.launch({channel: process.env.GRAIL_BROWSER_CHANNEL || "chrome"})
try {
  const page = await browser.newPage()
  page.setDefaultTimeout(5000)
  const quantity = page.getByLabel("Quantity")
  const active = page.getByRole("checkbox", {name:"Active"})
  const submit = async status => {
    const [response] = await Promise.all([page.waitForNavigation(), page.getByRole("button").click()])
    assert.equal(response.status(), status)
  }
  await page.goto(process.argv[2] + "/items/2/edit")
  await active.check()
  await quantity.fill("4x")
  await submit(422)
  assert.equal(await quantity.inputValue(), "4x")
  assert.ok(await active.isChecked())

  // A broken hidden fallback must not turn a rejected pair into a
  // checked box that silently opts the user in on the next submit.
  await quantity.fill("7")
  await page.locator('input[type=hidden][name="item[active]"]').evaluate(el => el.value = "1")
  await submit(422)
  assert.equal(await active.getAttribute("aria-invalid"), "true")
  assert.equal(await active.isChecked(), false)
  await submit(200)
  assert.equal(await page.locator("output").textContent(), "7 false")
} finally {
  await browser.close()
}
