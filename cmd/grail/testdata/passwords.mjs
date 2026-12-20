import assert from "node:assert/strict"
import {createRequire} from "node:module"

const {chromium} = createRequire(import.meta.url)(process.env.GRAIL_PLAYWRIGHT)
const browser = await chromium.launch({channel: process.env.GRAIL_BROWSER_CHANNEL || "chrome"})
const base = process.argv[2]
try {
  const page = await browser.newPage()
  page.setDefaultTimeout(5000)
  async function login(password) {
    await page.getByLabel("Email address").fill("reset@example.org")
    await page.getByLabel("Password").fill(password)
    await page.getByRole("button", {name: "Sign in"}).click()
    await page.waitForURL(base + "/session")
  }
  await page.goto(base + "/session/new")
  await login("changed password")
  const reset = await browser.newPage()
  reset.setDefaultTimeout(5000)
  await reset.goto(base + "/session/new")
  await reset.getByText("Forgot password?").click()
  await reset.getByLabel("Email address").fill("reset@example.org")
  await reset.getByRole("button", {name: "Send reset link"}).click()
  await reset.getByRole("status").waitFor()
  const inbox = await reset.request.get(base + "/test-inbox")
  assert.equal(inbox.status(), 200)
  const url = base + await inbox.text()
  await reset.goto(url)
  const password = reset.getByLabel("New password")
  const confirm = reset.getByLabel("Confirm password")
  const update = await password.evaluate(field => field.form.action)
  const submit = async (value, confirmation = value) => {
    await password.fill(value)
    await confirm.fill(confirmation)
    assert.ok(await confirm.evaluate(field => field.form.checkValidity()), "browser validation blocked the server-side case")
    await reset.getByRole("button", {name: "Update password"}).click()
  }
  const limit = "é".repeat(36)
  for (const [value, confirmation, reason] of [
    ["browser reset", "different reset", /matching passwords/],
    [limit+"a", limit+"a", /72 bytes/],
  ]) {
    await submit(value, confirmation)
    const alert = reset.getByRole("alert")
    assert.match(await alert.innerText(), reason)
    assert.ok((await alert.boundingBox()).height > 10)
    assert.equal(await password.inputValue(), "")
    assert.equal(await confirm.inputValue(), "")
    assert.ok(reset.url() === update, "retry should render at the submitted URL")
    assert.ok(await password.evaluate(field => field.form.action) === update, "retry changed the target")
  }
  await submit(limit)
  await reset.waitForURL(base + "/session/new")
  await page.reload()
  assert.equal(page.url(), base + "/session/new")
  await login(limit)
  await reset.goto(url)
  assert.equal(reset.url(), base + "/passwords/new?expired=1")
} finally {
  await browser.close()
}
