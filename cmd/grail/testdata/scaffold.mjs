import assert from "node:assert/strict"
import {createRequire} from "node:module"

const {chromium} = createRequire(import.meta.url)(process.env.GRAIL_PLAYWRIGHT)
const browser = await chromium.launch({channel: process.env.GRAIL_BROWSER_CHANNEL || "chrome"})
try {
  const context = await browser.newContext()
  const page = await context.newPage()
  page.setDefaultTimeout(5000)
  const active = page.getByRole("checkbox", {name: "Active"})
  const email = page.getByLabel("Email")
  const bio = page.getByLabel("Bio")
  const text = '\nTea & </textarea><i>coffee</i>\n'
  async function submit(button, status, method) {
    const [response] = await Promise.all([
      page.waitForResponse(r => r.request().isNavigationRequest() && r.request().method() === "POST"),
      page.getByRole("button", {name: button}).click()
    ])
    assert.equal(response.status(), status)
    const fields = new URLSearchParams(response.request().postData())
    assert.equal(fields.getAll("authenticity_token").length, 1)
    assert.ok(fields.get("authenticity_token"))
    if (button === "Save Person") {
      assert.deepEqual(fields.getAll("person[active]"), method ? ["0"] : ["0", "1"])
    }
    assert.deepEqual(fields.getAll("_method"), method ? [method] : [])
  }

  await page.goto(process.argv[2] + "/people")
  await page.getByRole("link", {name: "New Person"}).click()
  assert.equal(await active.isChecked(), false)
  await active.check()
  await bio.fill(text)
  await submit("Save Person", 422)
  assert.equal(await active.isChecked(), true)
  assert.equal(await email.getAttribute("aria-invalid"), "true")
  assert.equal(await bio.inputValue(), text)
  assert.equal(await page.locator("i").count(), 0)
  await email.fill("ada@example.org")
  await submit("Save Person", 303)
  const show = page.url()
  assert.match(show, /\/people\/\d+$/)
  assert.equal(await page.locator("dd").last().textContent(), text)
  await page.getByRole("link", {name: "Edit Person"}).click()
  assert.equal(await bio.inputValue(), text)
  assert.equal(await active.isChecked(), true)
  await active.uncheck()
  await bio.fill("Updated")
  await submit("Save Person", 303, "PATCH")
  assert.equal(await page.locator("dd").last().textContent(), "Updated")
  assert.equal(await page.locator("dd").first().textContent(), "false")
  await submit("Delete Person", 303, "DELETE")
  assert.equal(await page.getByText("No records yet.").count(), 1)
  assert.equal((await page.goto(show)).status(), 404)

  await page.goto(process.argv[2] + "/products/new")
  const name = page.getByLabel("Name")
  const count = page.getByLabel("Inventory count")
  await name.fill("Tea")
  await count.fill("7")
  await submit("Save Product", 303)
  const product = page.url()
  const reader = await context.newPage()
  await page.getByRole("link", {name: "Edit Product"}).click()
  const proposed = 'Tea & "coffee"'
  await name.fill(proposed)
  for (const [raw, message] of [
    ['7"><i>bad</i>', "Enter a whole number."],
    ["9223372036854775808", "Enter a whole number."],
    ["-1", "Cannot have negative stock."]
  ]) {
    await count.fill(raw)
    await submit("Save Product", 422, "PATCH")
    assert.equal(page.url(), product)
    assert.equal(await name.inputValue(), proposed)
    assert.equal(await count.inputValue(), raw)
    assert.equal(await count.getAttribute("aria-invalid"), "true")
    assert.equal(await count.evaluate(el => el.ariaDescribedByElements[0].textContent), message)
    assert.equal(await page.locator("i").count(), 0)
    await reader.goto(product)
    assert.deepEqual(await reader.locator("dd").allTextContents(), ["Tea", "7"])
  }
  await count.fill("0")
  await submit("Save Product", 303, "PATCH")
  assert.equal(page.url(), product)
  assert.deepEqual(await page.locator("dd").allTextContents(), [proposed, "0"])

  const productID = product.split("/").at(-1)
  await page.goto(process.argv[2] + "/reviews/new")
  const parent = page.getByLabel("Product ID")
  await parent.fill(productID)
  await page.getByLabel("Body").fill("Excellent")
  await submit("Save Review", 303)
  const review = page.url()
  assert.deepEqual(await page.locator("dd").allTextContents(), [productID, "Excellent"])
  await page.getByRole("link", {name: "Edit Review"}).click()
  assert.equal(await parent.inputValue(), productID)
  await parent.fill("9223372036854775807")
  await submit("Save Review", 422, "PATCH")
  assert.equal(await parent.getAttribute("aria-invalid"), "true")
  await reader.goto(review)
  assert.deepEqual(await reader.locator("dd").allTextContents(), [productID, "Excellent"])
  await parent.fill(productID)
  await page.getByLabel("Body").fill("Updated")
  await submit("Save Review", 303, "PATCH")
  assert.deepEqual(await page.locator("dd").allTextContents(), [productID, "Updated"])
  await submit("Delete Review", 303, "DELETE")
  assert.equal((await page.goto(review)).status(), 404)
} finally {
  await browser.close()
}
