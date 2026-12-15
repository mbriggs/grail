import assert from "node:assert/strict"
import {createRequire} from "node:module"

const {chromium} = createRequire(import.meta.url)(process.env.GRAIL_PLAYWRIGHT)
const browser = await chromium.launch({channel: process.env.GRAIL_BROWSER_CHANNEL || "chrome"})
const base = process.argv[2]
try {
  const context = await browser.newContext()
  const page = await context.newPage()
  page.setDefaultTimeout(5000)
  const status = async (path, options) => (await context.request.get(base + path, {maxRedirects: 0, ...options})).status()
  assert.equal(await status("/products"), 200)
  assert.equal(await status("/products/export"), 302)
  assert.equal(await status("/export"), 302)
  assert.equal(await status("/webhook"), 401)
  assert.equal(await status("/webhook", {headers: {Authorization: "Bearer shop-hook"}}), 204)
  assert.equal((await context.request.post(base + "/session", {form:{password:"invalid"}})).status(),403)
  await page.goto(base + "/session")
  assert.equal(page.url(), base + "/session/new")
  async function signIn(password, status) {
    await page.getByLabel("Email address").fill("ada@example.org")
    await page.getByLabel("Password").fill(password)
    const [response] = await Promise.all([
      page.waitForResponse(r => r.request().method() === "POST"),
      page.getByRole("button", {name: "Sign in"}).click()
    ])
    assert.equal(response.status(), status)
  }
  await signIn("not for display", 401)
  await page.getByRole("alert").waitFor()
  assert.equal(await page.getByLabel("Password").getAttribute("value"), null)
  assert.doesNotMatch(await page.content(), /not for display/)
  await page.goto(base + "/session/new?return_to=%2F%2Fother.example")
  assert.equal(await page.locator('[name="return_to"]').inputValue(), "/session")
  const orders = "/orders?sort=desc&tag=tea%20time"
  await page.goto(base + orders)
  assert.equal(await page.locator('[name="return_to"]').inputValue(), orders)
  await signIn("secret phrase", 303)
  await page.waitForURL(base + orders)
  await page.getByRole("link", {name: "New Order"}).waitFor()
  assert.equal(await status("/products/export"), 204)
  assert.equal(await status("/export"), 204)
  assert.equal(await status("/webhook"), 401)
  await page.goto(base + "/session")
  await page.getByText("Signed in as ada@example.org").waitFor()
  const token = (await context.cookies()).find(c => c.name === "session_token")
  assert.ok(token.httpOnly)
  assert.equal(token.sameSite, "Lax")
  const second = await browser.newContext()
  await second.addCookies([token])
  const replay = await second.newPage()
  await replay.goto(base + "/session")
  assert.equal(replay.url(), base + "/session")
  await page.getByRole("button", {name: "Sign out"}).click()
  await page.waitForURL(base + "/session/new")
  assert.equal(await status("/orders"), 302)
  assert.equal(await status("/products"), 200)
  assert.equal(await status("/export"), 302)
  await replay.reload()
  assert.equal(replay.url(), base + "/session/new")
} finally {
  await browser.close()
}
