import assert from "node:assert/strict"
import {base, browser, errors} from "../../testdata/browser.mjs"

try {
  const context = await browser.newContext()
  context.setDefaultTimeout(5000)
  context.on("page", page => page.on("pageerror", error => errors.push(String(error))))
  const images = []
  context.on("response", response => {
    if (response.url().includes("/assets/lanyard-")) images.push(response)
  })
  const old = await context.newPage()
  const fresh = await context.newPage()
  const url = base + "/first_run"
  async function check(page, script, style) {
    assert.deepEqual(await page.evaluate(() => {
      const root = document.documentElement
      return [root.dataset.avatarRevision || "old", getComputedStyle(root).getPropertyValue("--style-revision").trim() || "old"]
    }), [script, style])
    const image = page.locator("img.lanyard")
    assert.match(await image.getAttribute("src"), /^\/assets\/lanyard-[a-f0-9]{64}\.svg$/)
    assert.ok(await image.evaluate(el => el.naturalWidth > 0))
    const file = page.locator('input[type="file"]')
    await file.setInputFiles("assets/campfire-icon.png")
    assert.match(await page.locator("#preview").getAttribute("src"), /^blob:/)
    await file.setInputFiles([])
    assert.equal(await page.locator("#preview").getAttribute("src"), "/assets/default-avatar.svg")
  }
  await old.goto(url)
  await check(old, "old", "old")
  await old.fill('[name="user[name]"]', "Ada")
  await old.fill('[name="user[email_address]"]', "ada@example.org")
  await old.fill('[name="user[password]"]', "secret123456")

  for (const [script, style] of [["next", "old"], ["old", "next"], ["next", "next"]]) {
    assert.equal((await context.request.post(base + "/deploy")).status(), 204)
    await fresh.goto(url)
    await check(fresh, script, style)
    await check(old, "old", "old")
  }

  assert.equal(images.length, 4)
  assert.match(images[0].headers()["cache-control"], /immutable/)
  const [response] = await Promise.all([
    old.waitForResponse(r => r.url() === url && r.request().method() === "POST"),
    old.click("button.submit")
  ])
  assert.equal(response.status(), 302)
  assert.ok((await context.cookies()).some(c => c.name === "session_token"))
  assert.deepEqual(errors, [])
} finally {
  await browser.close()
}
