import assert from "node:assert/strict"
import {createRequire} from "node:module"

const {chromium} = createRequire(import.meta.url)(process.env.GRAIL_PLAYWRIGHT)
const [url, ada, pat, probe] = process.argv.slice(2)
const browser = await chromium.launch({channel:process.env.GRAIL_BROWSER_CHANNEL || "chrome"})
try {
  async function visit(value, room) {
    const page = await browser.newPage()
    page.setDefaultTimeout(5000)
    await page.context().addCookies([{url, name:"session_token", value}])
    if (room === 2) await page.addInitScript(() => {
      navigator.setAppBadge = async n => { window.appBadge = n }
      navigator.clearAppBadge = async () => { window.appBadge = 0 }
    })
    await page.clock.install()
    await page.goto(url + "/rooms/" + room)
    await page.locator("[data-connected]").waitFor({state:"attached"})
    return page
  }
  const tab = await visit(ada,1)
  const sidebar = await visit(ada,2)
  const sender = await visit(pat,1)
  const badge = sidebar.locator('#rooms [data-room="1"] .unread')
  const menu = sidebar.locator("#menu-toggle")
  const dot = () => menu.evaluate(button => getComputedStyle(button, "::after").content !== "none")
  await sidebar.locator('#rooms [data-room="1"]').waitFor()
  assert.equal(await sidebar.evaluate(() => window.appBadge), 0)
  async function count(expected) {
    const deadline = Date.now() + 5000
    for (;;) {
      const response = await tab.request.get(probe)
      assert.ok(response.ok())
      const actual = Number(await response.text())
      if (actual === expected) return
      if (Date.now() > deadline) assert.fail("Expected " + expected + " active visits, got " + actual)
      await new Promise(resolve => setTimeout(resolve, 25))
    }
  }
  async function visibility(state) {
    await tab.evaluate(state => {
      Object.defineProperty(document,"visibilityState",{value:state,configurable:true})
      document.dispatchEvent(new Event("visibilitychange"))
    },state)
  }
  async function reconnect() {
    for (const action of ["disconnect","connect"]) {
      await tab.evaluate(async action => {
        const {cable} = await import("/assets/turbo.min.js")
        const consumer = await cable.getConsumer()
        consumer[action]()
      },action)
      await tab.locator("[data-connected]").waitFor({state:action==="connect"?"attached":"detached"})
      await count(action==="connect"?1:0)
    }
  }
  await count(1)
  await visibility("hidden")
  await tab.clock.fastForward(5100)
  await count(0)
  await reconnect()
  await tab.clock.fastForward(5100)
  await count(0)
  const field = sender.locator("#composer [contenteditable=true]")
  await field.pressSequentially("Away")
  await field.press("Enter")
  await badge.waitFor()
  assert.equal(await sidebar.evaluate(() => window.appBadge), 1)
  await sidebar.setViewportSize({width:390,height:844})
  assert.ok(await dot())
  assert.equal(await menu.getAttribute("aria-label"), "Room menu, unread messages")
  if (process.env.ONCE_CAPTURE) await sidebar.screenshot({path:process.env.ONCE_CAPTURE+"unread.png"})
  await menu.click()
  assert.ok(!await dot())
  await badge.waitFor()
  await sidebar.keyboard.press("Escape")
  assert.ok(await dot())
  // Once's ClosingNotificationsTest supplies a service worker registration.
  // Use the actual read event from another browser with the same account.
  await sidebar.evaluate(() => {
    window.closedNotifications = []
    const notification = (room_id, at) => ({
      data: {room_id, at}, close() { this.closed = true; window.closedNotifications.push([room_id, at]) }
    })
    const notifications = [notification(1, 1), notification(1, 4102444800), notification(2, 1)]
    window.notifyAgain = () => notifications.push(notification(1, 2))
    navigator.serviceWorker.getRegistration = async () => ({ getNotifications: async () => notifications.filter(n => !n.closed) })
  })
  await visibility("visible")
  await tab.clock.fastForward(5100)
  await count(1)
  await sidebar.waitForFunction(() => window.closedNotifications.length > 0)
  assert.deepEqual(await sidebar.evaluate(() => window.closedNotifications), [[1, 1]])
  await badge.waitFor({state:"detached"})
  assert.equal(await sidebar.evaluate(() => window.appBadge), 0)
  assert.ok(!await dot())
  assert.equal(await menu.getAttribute("aria-label"), "Room menu")
  await sidebar.setViewportSize({width:1280,height:844})
  await sidebar.evaluate(() => window.notifyAgain())
  await reconnect()
  await sidebar.waitForFunction(() => window.closedNotifications.length > 1)
  assert.deepEqual(await sidebar.evaluate(() => window.closedNotifications), [[1, 1], [1, 2]])
  const second = await visit(ada,1)
  await count(2)
  await second.close()
  await count(1)
  await visibility("hidden")
  await visibility("visible")
  await tab.clock.fastForward(5100)
  await count(1)

  // Ada's self conversation is newer until Pat posts in their direct.
  await sidebar.locator('#ping-list > [data-room="4"]:first-child').waitFor()
  await sender.goto(url + "/users/me/profile")
  await sender.getByLabel("Name",{exact:true}).fill("Pat Jones")
  await sender.getByRole("button",{name:"Save profile"}).click()
  await sender.getByRole("status").filter({hasText:"✓"}).waitFor()
  const avatar = await sender.locator("#preview").screenshot()
  await sender.getByLabel("Avatar").setInputFiles({name:"pat.png",mimeType:"image/png",buffer:avatar})
  await sender.getByText("It may take up to 30 minutes to change everywhere.").waitFor()
  const photo = await sender.locator("#preview").getAttribute("src")
  await sender.goto(url + "/rooms/3")
  await sender.locator("[data-connected]").waitFor({state:"attached"})
  await field.pressSequentially("Direct")
  await field.press("Enter")
  const newest = sidebar.locator('#ping-list > [data-room="3"]:first-child .unread')
  await newest.waitFor()
  const portrait = sidebar.getByRole("link",{name:"Ping with Pat",exact:true}).locator("img")
  await portrait.evaluate(img=>img.decode())
  assert.equal(await portrait.getAttribute("src"),photo)
  await field.pressSequentially("Another direct")
  await field.press("Enter")
  await sender.getByText("Another direct", {exact:true}).first().waitFor()
  await sidebar.reload()
  await newest.waitFor()
  assert.equal(await sidebar.evaluate(() => window.appBadge), 1)
  await visibility("hidden")
  await tab.clock.fastForward(5100)
  await count(0)
  await sender.goto(url + "/rooms/1")
  await sender.locator("[data-connected]").waitFor({state:"attached"})
  await field.pressSequentially("Another room")
  await field.press("Enter")
  await badge.waitFor()
  assert.equal(await sidebar.evaluate(() => window.appBadge), 2)
  await visibility("visible")
  await tab.clock.fastForward(5100)
  await badge.waitFor({state:"detached"})
  assert.equal(await sidebar.evaluate(() => window.appBadge), 1)
  await sidebar.locator('#rooms [data-room="3"] a').click()
  await sidebar.waitForURL("**/rooms/3")
  await sidebar.getByRole("heading",{name:"Ping with Pat Jones",exact:true}).waitFor()
  await sidebar.waitForFunction(() => window.appBadge === 0)
  await sidebar.locator('#rooms [data-room="3"] a').waitFor()
  await newest.waitFor({state:"detached"})
} finally {
  await browser.close()
}
