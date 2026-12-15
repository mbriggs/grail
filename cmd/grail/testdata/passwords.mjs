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
  const submit = async confirmation => {
    await reset.getByLabel("New password").fill("browser reset")
    await reset.getByLabel("Confirm password").fill(confirmation)
    await reset.getByRole("button", {name: "Update password"}).click()
  }
  await submit("mismatch")
  await reset.getByRole("alert").waitFor()
  assert.equal(await reset.getByLabel("New password").inputValue(), "")
  await submit("browser reset")
  await reset.waitForURL(base + "/session/new")
  await page.reload()
  assert.equal(page.url(), base + "/session/new")
  await login("browser reset")
  await reset.goto(url)
  assert.equal(reset.url(), base + "/passwords/new?expired=1")
} finally {
  await browser.close()
}
