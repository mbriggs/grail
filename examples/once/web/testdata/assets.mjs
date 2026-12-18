import assert from "node:assert/strict"
import {createRequire} from "node:module"

const {chromium} = createRequire(import.meta.url)(process.env.GRAIL_PLAYWRIGHT)
const base = process.argv[2]
const browser = await chromium.launch({channel:process.env.GRAIL_BROWSER_CHANNEL || "chrome"})
try {
  const context = await browser.newContext()
  context.setDefaultTimeout(5000)
  const errors = [], images = []
  context.on("page", page => page.on("pageerror", error => errors.push(String(error))))
  context.on("response", response => {
    if (response.url().includes("/assets/lanyard-")) images.push(response)
  })
  const old = await context.newPage()
  const fresh = await context.newPage()
  const url = base + "/first_run"
  async function check(page, script, style) {
    assert.deepEqual(await page.evaluate(() => {
      const root = document.documentElement
      return [root.dataset.preview || "old", getComputedStyle(root).getPropertyValue("--revision").trim() || "old"]
    }), [script, style])
    const image = page.locator(".nametag__lanyard")
    assert.match(await image.getAttribute("src"), /^\/assets\/lanyard-[a-f0-9]{64}\.svg$/)
    assert.ok(await image.evaluate(el => el.naturalWidth > 0))
    const file = page.locator('input[type="file"]')
    await file.setInputFiles("assets/campfire-icon.png")
    assert.match(await page.locator("#preview").getAttribute("src"), /^blob:/)
    await file.setInputFiles([])
    assert.equal(await page.locator("#preview").evaluate(el => el.src), base + "/assets/default-avatar.svg")
  }
  await old.goto(url)
  await check(old, "old", "old")
  await old.getByLabel("Name").fill("Ada")
  await old.getByLabel("Email address").fill("ada@example.org")
  await old.getByLabel("Password").fill("secret123456")
  for (const [script, style] of [["next","old"], ["old","next"], ["next","next"]]) {
    assert.equal((await context.request.post(base + "/deploy")).status(), 204)
    await fresh.goto(url)
    await check(fresh, script, style)
    await check(old, "old", "old")
  }
  assert.equal(images.length, 4)
  assert.match(images[0].headers()["cache-control"], /immutable/)
  const signup = old.waitForResponse(r => r.url() === url && r.request().method() === "POST")
  await old.getByRole("button",{name:"Save"}).click()
  assert.equal((await signup).status(), 302)
  await old.waitForURL("**/rooms/1")
  assert.ok((await context.cookies()).some(c => c.name === "session_token"))
  assert.deepEqual(errors, [])
} finally {
  await browser.close()
}
