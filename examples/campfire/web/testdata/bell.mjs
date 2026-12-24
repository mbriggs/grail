import assert from "node:assert/strict"
import {signedInPage} from "./actions.mjs"
import {launch} from "../../testdata/browser.mjs"

const [url, token, key] = process.argv.slice(2)
const browser = await launch()
try {
  const page = await signedInPage(browser, url, token, {permissions:["notifications"]})
  await page.addInitScript(() => {
    PushManager.prototype.subscribe = async options => {
      window.options = options
      if (!window.available) throw new DOMException("Push service error","AbortError")
      return {
        toJSON() { return {endpoint:"https://web.push.apple.com/abc",keys:{p256dh:"abc",auth:"xyz"}} },
        async unsubscribe() { window.unsubscribed = true }
      }
    }
  })
  await page.addInitScript(() => {
    const query = matchMedia.bind(window)
    window.matchMedia = name => name === "(display-mode: standalone)" ? {matches: !!localStorage.installed} : query(name)
    const get = navigator.serviceWorker.getRegistration.bind(navigator.serviceWorker)
    if (!sessionStorage.checked) {
      sessionStorage.checked = "1"
      const gate = new Promise(resolve => { window.finishCheck = resolve })
      navigator.serviceWorker.getRegistration = async (...args) => {
        await gate
        return get(...args)
      }
    }
  })
  await page.goto(url + "/rooms/1")
  const icon = page.locator("#subscribe img:visible")
  assert.match(await icon.getAttribute("src"), /^\/assets\/notification-bell-loading-[a-f0-9]{64}\.svg$/)
  await icon.evaluate(img => img.decode())
  await page.evaluate(() => window.finishCheck())
  await page.waitForSelector("#subscribe.btn--pulsing")
  assert.equal(await icon.getAttribute("src"), "/assets/notification-bell-alert.svg")
  await icon.evaluate(img => img.decode())
  assert.ok(await page.locator("#subscribe").evaluate(el => el.getAnimations().some(a => a.animationName === "pulsing-outline")))
  const bell = page.getByRole("button",{name:"Notification settings for this room"})
  const dialog = page.getByRole("dialog")
  const workerReady = page.context().waitForEvent("serviceworker")
  await bell.click()
  const worker = await workerReady
  assert.equal(await page.locator("#subscribe.btn--pulsing").count(), 0)
  await dialog.waitFor()
  assert.equal(await dialog.locator("h2").innerText(),"This browser can’t get notifications")
  assert.match(await dialog.innerText(),/Use another browser/)
  assert.doesNotMatch(await dialog.innerText(),/Brave/)
  await dialog.getByRole("button").click()
  await page.evaluate(() => { navigator.brave = {} })
  await bell.click()
  await dialog.waitFor()
  assert.match(await dialog.innerText(),/turn on Use Google services for push messaging, then restart Brave/)
  assert.doesNotMatch(await dialog.innerText(),/Use another browser/)
  await dialog.getByRole("button").click()
  await page.evaluate(() => { window.available = true })
  let status = 422
  await page.route("**/users/me/push_subscriptions", route => route.fulfill({status}))
  await bell.click()
  await dialog.waitFor()
  assert.equal(await page.evaluate(() => window.unsubscribed), true)
  await dialog.getByRole("button").click()
  status = 200
  // Running out of local storage cannot undo an accepted registration.
  await page.evaluate(() => {
    Storage.prototype.setItem = () => { throw new DOMException("full", "QuotaExceededError") }
  })
  await bell.click()
  await page.getByRole("button",{name:"Notifying about @ mentions"}).waitFor()
  assert.equal(await dialog.isVisible(), false)
  assert.deepEqual(await page.evaluate(() => window.options), {userVisibleOnly:true,applicationServerKey:key})

  // Drive the installed worker without contacting a push provider.
  const events = await worker.evaluate(async () => {
    const calls = []
    self.registration.showNotification = async (title, options) => calls.push([title,options.body])
    self.navigator.setAppBadge = async count => calls.push(count)
    const data = {title:"All Talk",options:{body:"Hello",data:{badge:2}}}
    const event = new PushEvent("push",{data:JSON.stringify(data)})
    event.waitUntil = promise => { event.work = promise }
    self.dispatchEvent(event)
    await event.work
    return calls
  })
  assert.deepEqual(events,[["All Talk","Hello"],2])

  const clicks = await worker.evaluate(async () => {
    const calls = []
    let focused = true
    self.clients.matchAll = async () => [{focused, navigate:async url => calls.push(["navigate",url])}]
    self.clients.openWindow = async url => calls.push(["open",url])
    async function click(path) {
      const event = new Event("notificationclick")
      event.notification = {data:{path},close:() => calls.push("closed")}
      event.waitUntil = promise => { event.work = promise }
      self.dispatchEvent(event)
      await event.work
    }
    await click("/rooms/1")
    focused = false
    await click("/rooms/2")
    await click("//other.example/rooms/3")
    return calls
  })
  assert.deepEqual(clicks,["closed",["navigate",url+"/rooms/1"],"closed",["open",url+"/rooms/2"],"closed"])

  await page.reload()
  await page.waitForSelector('#subscribe img[src$="bell-alert.svg"]:visible')
  assert.equal(await page.locator("#subscribe.btn--pulsing").count(), 0)
  async function denied() {
    await page.evaluate(() => Object.defineProperty(Notification,"permission",{value:"denied"}))
    await bell.click()
    await dialog.waitFor()
    assert.equal(await dialog.locator("h2").innerText(),"Notifications aren’t allowed")
  }
  await denied()
  assert.deepEqual(await dialog.locator("details:visible summary").allInnerTexts(), ["Check your Chrome settings"])
  assert.match(await dialog.locator("details[open]").innerText(), /Site settings/)
  await dialog.locator('img[alt="View site information"]').evaluate(img => img.decode())
  await dialog.getByRole("button").click()
  await page.evaluate(() => { localStorage.installed = "yes" })
  await page.reload()
  await page.waitForSelector("#subscribe.btn--pulsing")
  await denied()
  const settings = dialog.getByText("Check your Chrome settings")
  await settings.click()
  assert.equal(await dialog.locator("details[open]").count(), 0)
  await settings.click()
  assert.match(await dialog.innerText(), /Site settings/)
  await page.reload()
  await page.waitForSelector('#subscribe img[src$="bell-alert.svg"]:visible')
  assert.equal(await page.locator("#subscribe.btn--pulsing").count(), 0)
  // An iPhone tab needs installation help even in Chrome. Emulate the
  // request headers and viewport, leaving native installation to device tests.
  await page.setExtraHTTPHeaders({"User-Agent":"iPhone AppleWebKit/605 CriOS/140 Mobile Safari/605"})
  await page.setViewportSize({width:390,height:844})
  await page.reload()
  await page.waitForSelector('#subscribe img[src$="bell-alert.svg"]:visible')
  await denied()
  assert.deepEqual(await dialog.locator("details:visible summary").allInnerTexts(), ["Install Campfire as a web app."])
  assert.match(await dialog.locator("details[open]").innerText(), /Add to Home Screen/)
  assert.ok(await dialog.evaluate(el => el.scrollWidth <= el.clientWidth))
  await page.setExtraHTTPHeaders({})
  // An existing subscription can resolve before Turbo upgrades the frame.
  await page.addInitScript(() => {
    Storage.prototype.getItem = () => { throw new DOMException("blocked", "SecurityError") }
    PushManager.prototype.getSubscription = async () => ({
      toJSON() { return {endpoint:"https://web.push.apple.com/abc",keys:{p256dh:"abc",auth:"xyz"}} }
    })
  })
  const synced = page.waitForResponse(r => r.url() === url+"/users/me/push_subscriptions" && r.request().method() === "POST")
  await page.reload()
  assert.equal((await synced).status(), 200)
  await page.getByRole("button",{name:"Notifying about @ mentions"}).waitFor()
} finally {
  await browser.close()
}
