import {cableConnection} from "./connection.mjs"
import assert from "node:assert/strict"
import {launch} from "../../testdata/browser.mjs"

const [url, ada, pat, probe] = process.argv.slice(2)
const browser = await launch()
try {
  async function visit(value, room, hidden = false) {
    const page = await browser.newPage()
    page.setDefaultTimeout(5000)
    await page.context().addCookies([{url, name:"session_token", value}])
    if (hidden) await page.addInitScript(() => {
      Object.defineProperty(document,"visibilityState",{value:"hidden",configurable:true})
    })
    if (room === 2) await page.addInitScript(() => {
      navigator.setAppBadge = async n => { window.appBadge = n }
      navigator.clearAppBadge = async () => { window.appBadge = 0 }
    })
    await page.clock.install()
    await Promise.all([presenceConfirmed(page), page.goto(url + "/rooms/" + room)])
    await page.locator("[data-connected]").waitFor({state:"attached"})
    return page
  }
  // The room HTML can arrive before Cable. Opening it should dismiss
  // existing notifications locally without waiting for a read broadcast.
  const stalled = await browser.newPage()
  stalled.setDefaultTimeout(5000)
  await stalled.context().addCookies([{url, name:"session_token", value:ada}])
  await stalled.addInitScript(() => {
    window.closedNotifications = []
    navigator.serviceWorker.getRegistration = async () => ({
      getNotifications() {
        const opened = Number(document.querySelector("[data-stream]").dataset.openedAt)
        const notification = (room_id, time) => ({
          data: {room_id, at:time / 1e6}, close() { window.closedNotifications.push([room_id, time - opened]) }
        })
        return [notification(1, opened), notification(1, opened + 1), notification(2, opened)]
      }
    })
  })
  await stalled.routeWebSocket("**/*", () => {})
  await stalled.goto(url + "/rooms/1")
  await stalled.locator("[data-stream]").waitFor({state:"attached"})
  await stalled.waitForFunction(() => window.closedNotifications.length > 0)
  assert.deepEqual(await stalled.evaluate(() => window.closedNotifications), [[1, 0]])
  await stalled.close()

  const tab = await visit(ada,1,true)
  // Only the page clock advances. Real server pings can't keep up with
  // it, so drive reconnects explicitly instead of timing out the socket.
  await tab.evaluate(async () => {
    const {cable} = await import("/assets/turbo.min.js")
    const consumer = await cable.getConsumer()
    consumer.connection.monitor.constructor.staleThreshold = 300
  })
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
  // A connected timeline doesn't mean the presence timer has started.
  function presenceConfirmed(page) {
    return page.waitForEvent("websocket").then(socket => socket.waitForEvent("framereceived", {
      predicate({payload}) {
        const frame = JSON.parse(payload)
        return frame.type === "confirm_subscription" && JSON.parse(frame.identifier).channel === "PresenceChannel"
      }
    }))
  }
  async function reconnect() {
    await cableConnection(tab,"disconnect")
    await count(0)
    await Promise.all([presenceConfirmed(tab), cableConnection(tab,"connect")])
    await count(1)
  }
  await count(1)
  // A background tab receives no visibilitychange on initial connection.
  await tab.clock.fastForward(5100)
  await count(0)
  await visibility("visible")
  await tab.clock.fastForward(5100)
  await count(1)
  await visibility("hidden")
  await tab.clock.fastForward(5100)
  await count(0)
  // Returning during the reconnect grace period should neither end the
  // new visit nor send a duplicate read that dismisses newer notifications.
  const actions = []
  tab.on("websocket", socket => socket.on("framesent", ({payload}) => {
    const frame = JSON.parse(payload)
    if (frame.command === "message" && JSON.parse(frame.identifier).channel === "PresenceChannel") {
      actions.push(JSON.parse(frame.data).action)
    }
  }))
  await reconnect()
  await visibility("visible")
  await tab.clock.fastForward(5100)
  await count(1)
  await tab.clock.fastForward(45000)
  await visibility("hidden")
  await tab.clock.fastForward(5100)
  await count(0)
  assert.deepEqual(actions,["refresh","absent"])
  await reconnect()
  await tab.clock.fastForward(5100)
  await count(0)
  // Loading the other pages can outlast the hidden tab’s five-second
  // grace period. Start them only once the reconnect checks finish.
  const [sidebar, sender] = await Promise.all([visit(ada,2), visit(pat,1)])
  const badge = sidebar.locator('#rooms [data-room="1"] .unread')
  const menu = sidebar.locator("#menu-toggle")
  const dot = () => menu.evaluate(button => getComputedStyle(button, "::after").content !== "none")
  // The timeline can connect before the sidebar has applied its first snapshot.
  await sidebar.waitForFunction(() => window.appBadge === 0)
  await sidebar.locator('#rooms [data-room="1"]').waitFor()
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
  function installNotifications(room) {
    window.closedNotifications = []
    const notification = (room_id, at) => ({
      data: {room_id, at}, close() { this.closed = true; window.closedNotifications.push([room_id, at]) }
    })
    const notifications = [notification(room, 1), notification(room, 4102444800), notification(2, 1)]
    window.notifyAgain = () => notifications.push(notification(room, 2))
    navigator.serviceWorker.getRegistration = async () => ({ getNotifications: async () => notifications.filter(n => !n.closed) })
  }
  await sidebar.evaluate(installNotifications, 1)
  // Delay an unread snapshot until after another tab reads the room.
  // Await the subscription callback so the assertion runs after rendering.
  const held = Promise.withResolvers()
  await sidebar.route(url+"/users/me/sidebar", route => held.resolve(route), {times:1})
  const rendered = sidebar.evaluate(async () => {
    const {cable} = await import("/assets/turbo.min.js")
    const consumer = await cable.getConsumer()
    const list = consumer.subscriptions.subscriptions.find(s => JSON.parse(s.identifier).channel === "SidebarChannel")
    await list.received("refresh")
  })
  const route = await held.promise
  const snapshot = await route.fetch()
  assert.ok(snapshot.ok())
  assert.match(await snapshot.text(), /class="unread"/)
  await visibility("visible")
  await tab.clock.fastForward(5100)
  await count(1)
  await sidebar.waitForFunction(() => window.closedNotifications.length > 0)
  assert.deepEqual(await sidebar.evaluate(() => window.closedNotifications), [[1, 1]])
  await badge.waitFor({state:"detached"})
  await route.fulfill({response:snapshot})
  await rendered
  assert.equal(await badge.count(), 0)
  assert.equal(await sidebar.evaluate(() => window.appBadge), 0)
  assert.ok(!await dot())
  assert.equal(await menu.getAttribute("aria-label"), "Room menu")
  // A busy room can invalidate the directory again before the browser
  // receives either of the first two snapshots. Only the last one applies.
  const burst = async slow => {
    const {cable} = await import("/assets/turbo.min.js")
    const consumer = await cable.getConsumer()
    const list = consumer.subscriptions.subscriptions.find(s => JSON.parse(s.identifier).channel === "SidebarChannel")
    const original = window.fetch
    const body = await (await original("/users/me/sidebar")).text()
    const release = Promise.withResolvers()
    const versionOnScreen = () => document.getElementById("shared-rooms").dataset.version
    let superseded
    let requests = 0
    window.fetch = async (path, options) => {
      if (path !== "/users/me/sidebar") return original(path, options)
      const version = ++requests
      if (version === slow) await release.promise
      // A superseded login redirect must not reload the current room.
      if (version === 1) return {redirected:true}
      if (version === 3) superseded = versionOnScreen() === "2"
      return new Response(body.replace('id="shared-rooms"', 'id="shared-rooms" data-version="'+version+'"'))
    }
    try {
      const updates = Array.from({length:20}, () => list.received("refresh"))
      const pending = requests
      // Let the faster request drain the queue before returning the slower one.
      await (slow === 1 ? updates[1] : updates[0])
      release.resolve()
      await Promise.all(updates)
      return {pending,requests,superseded,version:versionOnScreen()}
    } finally {
      window.fetch = original
    }
  }
  for (const slow of [1,2]) {
    assert.deepEqual(await sidebar.evaluate(burst,slow),{pending:2,requests:3,superseded:false,version:"3"})
  }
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
  await sidebar.evaluate(installNotifications, 3)
  await sidebar.locator('#rooms [data-room="3"] a').click()
  await sidebar.waitForURL("**/rooms/3")
  await sidebar.getByRole("heading",{name:"Ping with Pat Jones",exact:true}).waitFor()
  assert.equal(await sidebar.title(),"Pat Jones")
  await sidebar.waitForFunction(() => window.appBadge === 0)
  await sidebar.waitForFunction(() => window.closedNotifications.length > 0)
  assert.deepEqual(await sidebar.evaluate(() => window.closedNotifications), [[3, 1]])
  await sidebar.locator('#rooms [data-room="3"] a').waitFor()
  await newest.waitFor({state:"detached"})

  // Both conversations are open. Posting in either moves it to the
  // top in both tabs without giving Ada an unread badge.
  const self = await visit(ada,4)
  const first = (page, room) => page.locator(`#ping-list > [data-room="${room}"]:first-child`).waitFor()
  await first(self,3)
  await first(sidebar,3)
  await sender.goto(url + "/rooms/3")
  await sender.locator("[data-connected]").waitFor({state:"attached"})
  for (const [page, room] of [[self,4], [sender,3]]) {
    const input = page.locator("#composer [contenteditable=true]")
    await input.pressSequentially("Move room " + room)
    await input.press("Enter")
    for (const reader of [self, sidebar]) {
      await first(reader,room)
      assert.equal(await reader.locator("#ping-list .unread").count(), 0)
    }
  }
} finally {
  await browser.close()
}
