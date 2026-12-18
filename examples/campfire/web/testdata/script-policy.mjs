import assert from "node:assert/strict"
import {createRequire} from "node:module"

const {chromium} = createRequire(import.meta.url)(process.env.GRAIL_PLAYWRIGHT)
const [url, token] = process.argv.slice(2)
const browser = await chromium.launch({channel:process.env.GRAIL_BROWSER_CHANNEL || "chrome"})
try {
  const page = await browser.newPage()
  page.setDefaultTimeout(5000)
  await page.context().addCookies([{url, name:"session_token", value:token}])
  await page.addInitScript(() => {
    window.blocked = []
    document.addEventListener("securitypolicyviolation", event => window.blocked.push(event.blockedURI))
  })
  await page.goto(url + "/rooms/1")
  await page.locator("#composer [contenteditable=true]").waitFor()
  await page.evaluate(async () => {
    await navigator.serviceWorker.register("/service-worker.js")
    await navigator.serviceWorker.ready
  })
  assert.deepEqual(await page.evaluate(() => window.blocked), [])
  const attachment = url + "/rooms/1/messages/1/attachment"
  await page.evaluate(src => {
    const inline = document.createElement("script")
    inline.textContent = "window.inlineRan = true"
    document.head.append(inline)
    const upload = document.createElement("script")
    upload.src = src
    document.head.append(upload)
  }, attachment)
  await page.waitForFunction(src => blocked.includes("inline") && blocked.includes(src), attachment)
  assert.equal(await page.evaluate(() => window.inlineRan), undefined)
} finally {
  await browser.close()
}
