import assert from "node:assert/strict"
import {createRequire} from "node:module"

const {chromium} = createRequire(import.meta.url)(process.env.GRAIL_PLAYWRIGHT)
const [url, token, key] = process.argv.slice(2)
const browser = await chromium.launch({channel:process.env.GRAIL_BROWSER_CHANNEL || "chrome"})
try {
  const page = await browser.newPage({permissions:["notifications"]})
  page.setDefaultTimeout(5000)
  await page.context().addCookies([{url, name:"session_token", value:token}])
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
  await page.goto(url + "/rooms/1")
  const bell = page.getByRole("button",{name:"Notification settings for this room"})
  const dialog = page.getByRole("dialog")
  const workerReady = page.context().waitForEvent("serviceworker")
  await bell.click()
  const worker = await workerReady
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
  await bell.click()
  await page.getByRole("button",{name:"Notifying about @ mentions"}).waitFor()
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
  await page.evaluate(() => Object.defineProperty(Notification,"permission",{value:"denied"}))
  await bell.click()
  await dialog.waitFor()
  assert.equal(await dialog.locator("h2").innerText(),"Notifications aren’t allowed")
  await dialog.getByText("Check your Chrome settings").click()
  assert.match(await dialog.innerText(), /Site settings/)
  // An existing subscription can resolve before Turbo upgrades the frame.
  await page.addInitScript(() => {
    PushManager.prototype.getSubscription = async () => ({
      toJSON() { return {endpoint:"https://web.push.apple.com/abc",keys:{p256dh:"abc",auth:"xyz"}} }
    })
  })
  await page.reload()
  await page.getByRole("button",{name:"Notifying about @ mentions"}).waitFor()
} finally {
  await browser.close()
}
