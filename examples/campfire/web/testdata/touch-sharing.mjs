import assert from "node:assert/strict"
import {launchMedia, mediaEngine} from "../../testdata/browser.mjs"

const [url, token] = process.argv.slice(2)
const browser = await launchMedia()
try {
  const context = await browser.newContext({
    viewport:{width:390, height:844}, hasTouch:true, isMobile:mediaEngine !== "firefox"
  })
  await context.addCookies([{url, name:"session_token", value:token}])
  const page = await context.newPage()
  page.setDefaultTimeout(5000)
  await page.addInitScript(() => {
    // Hold the file request until the browser expires the tap.
    const fetch = window.fetch
    window.downloads = []
    window.attempts = []
    window.fetch = async (...args) => {
      if (String(args[0]).includes("/attachment?file=")) {
        window.downloads.push(navigator.userActivation.isActive)
        while (navigator.userActivation.isActive) await new Promise(requestAnimationFrame)
      }
      return fetch(...args)
    }
    navigator.canShare = () => true
    navigator.share = async data => {
      const active = navigator.userActivation.isActive
      window.attempts.push(active)
      if (data.files) console.debug("file share attempted")
      if (!active) throw new DOMException("Tap expired", "NotAllowedError")
      window.shared = data
    }
  })
  for (const [path, kind, input] of [
    ["/account/edit", "join link", "#invite_url"],
    ["/users/me/profile", "auto-login link", "#session_transfer_url"]
  ]) {
    await page.goto(url+path)
    const link = await page.locator(input).inputValue()
    await page.getByRole("button",{name:"Share "+kind, exact:true}).tap()
    assert.deepEqual(await page.evaluate(() => attempts),[true])
    assert.ok(await page.evaluate(() => shared.url) === link)
  }

  await page.goto(url+"/rooms/1")
  const icon = await (await context.request.get(url+"/assets/campfire-icon.png")).body()
  await page.locator("#composer [contenteditable=true]").waitFor()
  await page.locator("#files").setInputFiles({name:"touch.png", mimeType:"image/png", buffer:icon})
  await page.getByRole("button",{name:"Send", exact:true}).tap()
  await page.locator('article a[download="touch.png"]').tap()
  const viewer = page.getByRole("dialog",{name:/Image Viewer/})
  // Playwright locator polling can grant a fresh user gesture. Wait for
  // the page to report the first attempt without evaluating any script.
  await Promise.all([
    page.waitForEvent("console",{predicate:msg => msg.text() === "file share attempted", timeout:12000}),
    viewer.getByRole("button",{name:"Share file", exact:true}).tap()
  ])
  await viewer.getByRole("button",{name:"Ready, tap to share"}).tap()
  assert.deepEqual(await page.evaluate(() => attempts),[false,true])
  assert.deepEqual(await page.evaluate(() => downloads),[true])
  assert.equal(await page.evaluate(() => shared.files[0].name),"touch.png")
  const bytes = await page.evaluate(async () => Array.from(new Uint8Array(await shared.files[0].arrayBuffer())))
  assert.ok(icon.equals(Buffer.from(bytes)), "retry changed the original file")
} finally {
  await browser.close()
}
