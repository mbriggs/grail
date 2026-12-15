import assert from "node:assert/strict"
import {createRequire} from "node:module"

const {chromium} = createRequire(import.meta.url)(process.env.GRAIL_PLAYWRIGHT)
const browser = await chromium.launch({channel: process.env.GRAIL_BROWSER_CHANNEL || "chrome"})
try {
  const page = await browser.newPage()
  page.setDefaultTimeout(5000)
  const email = page.getByLabel("Email")
  const bio = page.getByLabel("Bio")
  const text = '\nTea & </textarea><i>coffee</i>\n'
  async function submit(status, method) {
    const [response] = await Promise.all([
      page.waitForResponse(r => r.request().isNavigationRequest() && r.request().method() === "POST"),
      page.getByRole("button", {name: method === "DELETE" ? "Delete Person" : "Save Person"}).click()
    ])
    assert.equal(response.status(), status)
    const fields = new URLSearchParams(response.request().postData())
    assert.equal(fields.getAll("authenticity_token").length, 1)
    assert.ok(fields.get("authenticity_token"))
    assert.deepEqual(fields.getAll("_method"), method ? [method] : [])
  }

  await page.goto(process.argv[2] + "/people")
  await page.getByRole("link", {name: "New Person"}).click()
  await bio.fill(text)
  await submit(422)
  assert.equal(await email.getAttribute("aria-invalid"), "true")
  assert.equal(await bio.inputValue(), text)
  assert.equal(await page.locator("i").count(), 0)
  await email.fill("ada@example.org")
  await submit(303)
  const show = page.url()
  assert.match(show, /\/people\/\d+$/)
  assert.equal(await page.locator("dd").last().textContent(), text)
  await page.getByRole("link", {name: "Edit Person"}).click()
  assert.equal(await bio.inputValue(), text)
  await bio.fill("Updated")
  await submit(303, "PATCH")
  assert.equal(await page.locator("dd").last().textContent(), "Updated")
  await submit(303, "DELETE")
  assert.equal(await page.getByText("No records yet.").count(), 1)
  assert.equal((await page.goto(show)).status(), 404)
} finally {
  await browser.close()
}
