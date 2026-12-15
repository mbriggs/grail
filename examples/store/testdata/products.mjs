import assert from "node:assert/strict"
import {createRequire} from "node:module"

const {chromium} = createRequire(import.meta.url)(process.env.GRAIL_PLAYWRIGHT)
const browser = await chromium.launch({channel: process.env.GRAIL_BROWSER_CHANNEL || "chrome"})
try {
  const context = await browser.newContext()
  context.setDefaultTimeout(5000)
  const page = await context.newPage()
  const other = await context.newPage()
  const name = page => page.getByLabel("Product name")
  const count = page => page.getByLabel("Inventory count")
  async function submit(tab, label, status) {
    const [response] = await Promise.all([
      tab.waitForResponse(r => r.request().isNavigationRequest() && r.request().method() === "POST"),
      tab.getByRole("button", {name: label, exact: true}).click()
    ])
    assert.equal(response.status(), status)
    const fields = new URLSearchParams(response.request().postData())
    assert.equal(fields.getAll("authenticity_token").length, 1)
    assert.ok(fields.get("authenticity_token"))
    return fields
  }

  await page.goto(process.argv[2])
  await page.getByRole("link", {name: /New product/}).click()
  const tea = 'Tea & "<mint>"'
  await name(page).fill(tea)
  await count(page).fill("3x")
  await submit(page, "Create product", 422)
  assert.equal(await name(page).inputValue(), tea)
  assert.equal(await count(page).inputValue(), "3x")
  assert.equal(await count(page).getAttribute("aria-invalid"), "true")
  assert.equal(await count(page).evaluate(field =>
    document.getElementById(field.getAttribute("aria-describedby"))?.textContent), "Enter a whole number.")
  await count(page).fill("0")
  const created = await submit(page, "Create product", 303)
  assert.equal(created.has("_method"), false)
  assert.equal(await page.getByRole("heading", {level: 1}).textContent(), tea)
  assert.equal(await page.getByRole("status").textContent(), `Created ${tea}.`)
  await page.reload()
  assert.equal(await page.getByRole("status").count(), 0)
  const product = page.url()
  const subscriber = await context.newPage()
  await subscriber.goto(product)
  const email = subscriber.getByLabel("Email address")
  await email.fill("invalid")
  await submit(subscriber, "Notify me", 422)
  assert.equal(await email.inputValue(), "invalid")
  assert.equal(await subscriber.getByRole("alert").textContent(), "Enter a valid email address.")
  await page.getByLabel("Email address").fill("buyer@example.org")
  await submit(page, "Notify me", 303)

  await page.getByRole("link", {name: "Edit product"}).click()
  await other.goto(page.url())
  await name(page).fill("Coffee")
  await count(page).fill("3")
  const edit = await submit(page, "Save changes", 303)
  assert.deepEqual(edit.getAll("_method"), ["PATCH"])
  assert.deepEqual(edit.getAll("version"), ["0"])
  assert.equal(await page.getByRole("status").textContent(), "Updated Coffee.")

  // The old form no longer applies, even if its email is still invalid.
  await submit(subscriber, "Notify me", 303)
  assert.equal(subscriber.url(), product)
  assert.equal(await subscriber.getByRole("heading", {level: 1}).textContent(), "Coffee")
  assert.equal(await email.count(), 0)
  assert.equal(await subscriber.getByRole("status").count(), 0)

  await name(other).fill("Stale tea")
  await count(other).fill("9")
  await submit(other, "Save changes", 409)
  assert.equal(await name(other).inputValue(), "Stale tea")
  assert.equal(await count(other).inputValue(), "9")
  assert.equal(await other.getByRole("button", {name: "Save changes"}).count(), 0)
  await other.getByRole("link", {name: "Reload latest version"}).click()
  assert.equal(await name(other).inputValue(), "Coffee")
  assert.equal(await count(other).inputValue(), "3")
  assert.equal(await other.locator('[name="version"]').inputValue(), "1")

  await other.getByRole("link", {name: "Français"}).click()
  const stock = other.getByLabel("Quantité en stock")
  for (const [value, message] of [
    ["douze", "Entrez un nombre entier."],
    ["-1", "La quantité en stock ne peut pas être négative."]
  ]) {
    await stock.fill(value)
    await submit(other, "Enregistrer", 422)
    assert.equal(await other.locator("html").getAttribute("lang"), "fr-CA")
    assert.equal(await stock.inputValue(), value)
    assert.equal(await stock.evaluate(field =>
      document.getElementById(field.getAttribute("aria-describedby"))?.textContent), message)
  }

  // Correct a count independently of the full editor, then submit an
  // outdated name change from the other tab.
  const patch = (tab, version, values, fileKey) => tab.evaluate(async ({version, values, fileKey}) => {
    const token = document.querySelector('[name="authenticity_token"]').value
    const headers = {"X-CSRF-Token": token}
    let body
    if (fileKey !== undefined) {
      body = new FormData()
      body.append("version", version)
      for (const [key, value] of Object.entries(values)) body.append(`product[${key}]`, value)
      if (fileKey) body.append(fileKey, new File(["5"], "quantity.txt"))
    } else {
      headers["Content-Type"] = "application/json"
      body = JSON.stringify({version, ...values})
    }
    return (await fetch("/api/products/1", {method: "PATCH", headers, body})).status
  }, {version, values, fileKey})
  assert.equal(await patch(page, 1, {name: "Rejected"}, "product[inventory_count]"), 422)
  assert.equal(await patch(page, 1, {inventory_count: 5}, "product[inventory_count]"), 422)
  assert.equal(await patch(page, 1, {inventory_count: 5}, "version"), 400)
  assert.equal(await patch(page, 1, {inventory_count: 5}), 204)
  assert.equal(await patch(other, 1, {name: "Stale"}), 409)
  assert.equal(await patch(page, 2, {name: "Espresso"}, ""), 204)
  await page.reload()
  assert.equal(await page.getByRole("heading", {level: 1}).textContent(), "Espresso")
  assert.equal(await page.locator(".facts dd").first().textContent(), "5")
} finally {
  await browser.close()
}
