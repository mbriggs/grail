import assert from "node:assert/strict"
import {launchBrowser} from "../../../internal/testcases/browser.mjs"

const browser = await launchBrowser("chromium")
try {
  const context = await browser.newContext({timezoneId:"America/Los_Angeles"})
  const page = await context.newPage()
  page.setDefaultTimeout(5000)
  const active = page.getByRole("checkbox", {name: "Active"})
  const email = page.getByLabel("Email")
  const day = page.getByLabel("Delivery on")
  const bio = page.getByLabel("Bio")
  const text = '\nTea & </textarea><i>coffee</i>\n'
  async function submit(button, status, method) {
    const submitter = page.getByRole("button", {name: button})
    if (button === "Save review" && !method) {
      const names = await submitter.evaluate(el => [...new FormData(el.form).keys()])
      assert.equal(names.filter(k => k === "authenticity_token").length, 1)
      assert.ok(!names.includes("_method"))
    }
    const [response] = await Promise.all([
      page.waitForResponse(r => r.request().isNavigationRequest() && r.request().method() === "POST"),
      submitter.click()
    ])
    assert.equal(response.status(), status)
    if (button === "Save review" && !method) {
      assert.match(response.request().headers()["content-type"], /^multipart\/form-data;/)
      return response
    }
    const fields = new URLSearchParams(response.request().postData())
    assert.equal(fields.getAll("authenticity_token").length, 1)
    assert.ok(fields.get("authenticity_token"))
    if (button === "Save person") {
      assert.deepEqual(fields.getAll("person[active]"), method ? ["0"] : ["0", "1"])
    }
    assert.deepEqual(fields.getAll("_method"), method ? [method] : [])
  }

  const base = process.argv[2]
  await page.goto(base + "/people")
  assert.equal(page.url(), base + "/session/new?return_to=%2Fpeople")
  await page.getByLabel("Email address").fill("customer@example.org")
  await page.getByLabel("Password").fill("test password")
  await page.getByRole("button", {name: "Sign in"}).click()
  await page.waitForURL(base + "/people")
  // The module loads under the default policy and leaves navigation to the browser.
  await page.waitForFunction(() => window.Turbo?.session.drive === false)
  // A generated controller needs no registration, even for elements added later.
  await page.evaluate(() => {
    const element = document.createElement("p")
    element.dataset.controller = "admin--stock-level"
    document.body.append(element)
  })
  await page.locator('[data-controller="admin--stock-level"]', {hasText: "connected"}).waitFor()
  await page.reload()
  await page.getByRole("link", {name: "New person"}).click()
  assert.equal(await active.isChecked(), false)
  assert.equal(await day.getAttribute("type"), "date")
  assert.equal(await day.inputValue(), "")
  await active.check()
  await bio.fill(text)
  await submit("Save person", 422)
  assert.equal(await active.isChecked(), true)
  assert.equal(await email.getAttribute("aria-invalid"), "true")
  assert.equal(await bio.inputValue(), text)
  assert.equal(await page.locator("i").count(), 0)
  assert.equal(await day.getAttribute("aria-invalid"), "true")
  await day.fill("2024-02-29")
  await email.fill("ada@example.org")
  await submit("Save person", 303)
  const show = page.url()
  assert.match(show, /\/people\/\d+$/)
  assert.equal(await page.locator("dd").last().textContent(), text)
  await page.getByRole("link", {name: "Edit person"}).click()
  assert.equal(await bio.inputValue(), text)
  assert.equal(await active.isChecked(), true)
  assert.equal(await day.inputValue(), "2024-02-29")
  for (const method of ["PATCH", "DELETE"]) {
    const status = await page.locator('input[name="version"]').evaluate(async (input, method) => {
      const data = new FormData(input.form)
      data.set("_method", method)
      data.append("version", new File(["0"], "version.txt"))
      return (await fetch(input.form.action, {method:"POST", body:data})).status
    }, method)
    assert.equal(status, 400)
  }
  await active.uncheck()
  // Native controls sanitize impossible dates. Simulate a custom client.
  await day.evaluate(input => { input.type = "text" })
  await day.fill("2025-02-29")
  await submit("Save person", 422, "PATCH")
  assert.equal(await day.inputValue(), "2025-02-29")
  assert.equal(await day.getAttribute("aria-invalid"), "true")
  const saved = await context.newPage()
  await saved.goto(show)
  assert.equal(await saved.getByText("2024-02-29", {exact:true}).count(), 1)
  await saved.close()
  const other = await browser.newContext()
  const stale = await other.newPage()
  stale.setDefaultTimeout(5000)
  await stale.goto(show)
  await stale.getByLabel("Email address").fill("customer@example.org")
  await stale.getByLabel("Password").fill("test password")
  await stale.getByRole("button", {name:"Sign in"}).click()
  await stale.waitForURL(show)
  const deletion = await other.newPage()
  await deletion.goto(show)
  await stale.getByRole("link", {name:"Edit person"}).click()
  const version = stale.locator('input[name="version"]')
  assert.equal(await version.inputValue(), "0")
  async function attempt(tab, button, status) {
    const [response] = await Promise.all([
      tab.waitForResponse(r => r.request().isNavigationRequest() && r.request().method() === "POST"),
      tab.getByRole("button", {name:button}).click()
    ])
    assert.equal(response.status(), status)
  }
  await day.fill("2025-03-01")
  await bio.fill("Updated")
  await submit("Save person", 303, "PATCH")
  assert.equal(await page.locator("dd").last().textContent(), "Updated")
  assert.equal(await page.locator("dd").first().textContent(), "false")
  assert.equal(await page.getByText("2025-03-01", {exact:true}).count(), 1)
  await stale.getByLabel("Email").fill("")
  await attempt(stale, "Save person", 422)
  assert.equal(await version.inputValue(), "0")
  await stale.getByLabel("Email").fill("other@example.org")
  await attempt(stale, "Save person", 409)
  await attempt(deletion, "Delete person", 409)
  // Chromium may still be committing its error document for an empty
  // 409 response. Reload the editor in a fresh tab in the same session.
  const refreshed = await other.newPage()
  refreshed.setDefaultTimeout(5000)
  assert.equal((await refreshed.goto(show + "/edit")).status(), 200)
  assert.equal(await refreshed.locator('input[name="version"]').inputValue(), "1")
  assert.equal(await refreshed.getByLabel("Bio").inputValue(), "Updated")
  await submit("Delete person", 303, "DELETE")
  await attempt(refreshed, "Save person", 404)
  await other.close()
  assert.equal(await page.getByText("No records here.").count(), 1)
  assert.equal((await page.goto(show)).status(), 404)

  await page.goto(process.argv[2] + "/products/new")
  const name = page.getByLabel("Name")
  const count = page.getByLabel("Inventory count")
  await name.fill("Tea")
  await count.fill("7")
  await submit("Save product", 303)
  const product = page.url()
  const reader = await context.newPage()
  await page.getByRole("link", {name: "Edit product"}).click()
  const proposed = 'Tea & "coffee"'
  await name.fill(proposed)
  for (const [raw, message] of [
    ['7"><i>bad</i>', "Enter a whole number."],
    ["9223372036854775808", "Enter a whole number."],
    ["-1", "Cannot have negative stock."]
  ]) {
    await count.fill(raw)
    await submit("Save product", 422, "PATCH")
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
  await submit("Save product", 303, "PATCH")
  assert.equal(page.url(), product)
  assert.deepEqual(await page.locator("dd").allTextContents(), [proposed, "0"])

  const productID = product.split("/").at(-1)
  await page.goto(process.argv[2] + "/reviews/new")
  const parent = page.getByLabel("Product", {exact: true})
  // Someone can send an ID that the list never offered.
  const choose = id => parent.evaluate((select, id) => {
    if (![...select.options].some(option => option.value === id)) select.add(new Option(id, id))
    select.value = id
  }, id)
  assert.equal(await parent.inputValue(), "")
  assert.ok((await parent.locator("option").allTextContents()).includes(proposed))
  const draft = page.getByLabel("Review file")
  const key = page.getByLabel("Import key")
  const file = {name: "private-notes.txt", mimeType: "text/plain", buffer: Buffer.from("Excellent")}
  // No submit button participates in requestSubmit(). The form itself must carry the file.
  await choose(productID)
  await draft.setInputFiles(file)
  await key.fill("demo-import-key")
  const [scripted] = await Promise.all([
    page.waitForResponse(r => r.request().isNavigationRequest() && r.request().method() === "POST"),
    draft.evaluate(input => input.form.requestSubmit())
  ])
  assert.equal(scripted.status(), 303)
  assert.match(scripted.request().headers()["content-type"], /^multipart\/form-data;/)
  await page.getByRole("link", {name: "Edit review"}).waitFor()
  assert.deepEqual(await page.locator("dd").allTextContents(), [proposed, "Excellent"])
  await page.goto(base + "/reviews/new")
  for (const [id, credential] of [[productID, "wrong-import-key"], ["9223372036854775807", "demo-import-key"]]) {
    await choose(id)
    await draft.setInputFiles(file)
    await key.fill(credential)
    const rejection = await submit("Save review", 422)
    const html = await rejection.text()
    assert.ok(!html.includes(credential) && !html.includes(file.name) && !html.includes("Excellent"))
    assert.equal(await parent.inputValue(), id)
    for (const control of [draft, key]) {
      assert.equal(await control.getAttribute("value"), null)
      assert.equal(await control.inputValue(), "")
    }
  }
  await choose(productID)
  await draft.setInputFiles(file)
  await key.fill("demo-import-key")
  await submit("Save review", 303)
  const review = page.url()
  assert.deepEqual(await page.locator("dd").allTextContents(), [proposed, "Excellent"])
  await page.getByRole("link", {name: "Edit review"}).click()
  assert.equal(await parent.inputValue(), productID)
  await choose("9223372036854775807")
  await submit("Save review", 422, "PATCH")
  assert.equal(await parent.getAttribute("aria-invalid"), "true")
  await reader.goto(review)
  assert.deepEqual(await reader.locator("dd").allTextContents(), [proposed, "Excellent"])
  await choose(productID)
  await page.getByLabel("Body").fill("Updated")
  await submit("Save review", 303, "PATCH")
  assert.deepEqual(await page.locator("dd").allTextContents(), [proposed, "Updated"])
  await submit("Delete review", 303, "DELETE")
  assert.equal((await page.goto(review)).status(), 404)

  // This context is in Los Angeles. The form labels and values must stay UTC.
  await page.goto(base + "/appointments/new")
  const startsAt = page.getByLabel("Starts at (UTC)")
  const expiresAt = page.getByLabel("Expires at (UTC)")
  assert.equal(await startsAt.getAttribute("type"), "datetime-local")
  await startsAt.fill("2024-02-29T23:59:59.123")
  await expiresAt.fill("2024-03-01T00:05")
  await submit("Save appointment", 303)
  assert.deepEqual(await page.locator("dd").allTextContents(), ["2024-02-29T23:59:59.123Z", "2024-03-01T00:05:00Z"])
  await page.getByRole("link", {name: "Edit appointment"}).click()
  assert.equal(await startsAt.inputValue(), "2024-02-29T23:59:59.123")
  assert.equal(await expiresAt.inputValue(), "2024-03-01T00:05")
  await submit("Save appointment", 303, "PATCH")
  await page.getByRole("link", {name: "Edit appointment"}).click()
  assert.equal(await page.locator('input[name="version"]').inputValue(), "0")
} finally {
  await browser.close()
}
