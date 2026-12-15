import assert from "node:assert/strict"
import {base, browser, errors, sharedRoom} from "./browser.mjs"

async function disconnect(path) {
  const response = await fetch(process.argv[3] + path, {method: "POST"})
  assert.equal(response.status, 204, await response.text())
}

try {
  const {ada, bea} = await sharedRoom()
  const editor = ada.locator(".compose .editable")
  await editor.fill("Hello!")
  await bea.waitForFunction(() => document.querySelector("#typing").textContent === "Ada is typing…")
  assert.equal(await ada.textContent("#typing"), "")
  await editor.fill("")
  await bea.waitForFunction(() => document.querySelector("#typing").textContent === "")
  await disconnect("/restart")
  await bea.waitForFunction(() => window.readyCount === 2, null, {timeout: 4000})
  await ada.evaluate(() => { window.originalComposer = document.querySelector(".compose") })
  await editor.fill("Hello again!")
  await bea.waitForFunction(() => document.querySelector("#typing").textContent === "Ada is typing…")
  await ada.getByText("Send", {exact: true}).click()
  await bea.bringToFront()
  await bea.locator("#timeline").getByText("Hello again!").waitFor()
  // Emptying the editor only means the submission was queued. Wait for
  // the sender's own confirmation before checking for duplicate cards.
  await ada.bringToFront()
  await ada.locator("#message-1").getByText("Hello again!", {exact: true}).waitFor()
  await ada.locator("#outbox article").waitFor({state: "detached"})
  assert.equal(await editor.innerText(), "")
  assert.equal(await ada.evaluate(() => window.originalComposer === document.querySelector(".compose")), true)
  assert.equal(await ada.locator("#message-1").count(), 1)
  await bea.bringToFront()
  // Use the real form endpoint while keeping both timelines mounted.
  await ada.waitForFunction(() => window.signedRoom && window.readyCount === 1 && !running)
  await bea.waitForFunction(() => !running)
  await bea.locator(".compose .editable").fill("unsent draft")
  await bea.evaluate(() => { window.originalMessage = document.querySelector("#message-1") })
  const loads = []
  bea.on("request", request => {
    if (request.method() === "GET" && request.url() === base + "/rooms/1") loads.push(request.url())
  })
  async function change(method, path, text) {
    const result = await ada.evaluate(async ({method, path, text}) => {
      const body = new URLSearchParams({
        authenticity_token: document.querySelector(".compose [name=authenticity_token]").value,
        "message[body]": text
      })
      if (method !== "POST") body.set("_method", method)
      const res = await fetch("/rooms/1/messages" + path, {method: "POST", body, redirect: "manual"})
      return res.type
    }, {method, path, text})
    assert.equal(result, "opaqueredirect")
  }
  await change("POST", "", "Second message")
  await bea.locator("#message-2").getByText("Second message").waitFor()
  await ada.locator("#message-2 summary").click()
  await ada.locator("#message-2 .message-actions").getByText("Edit", {exact: true}).waitFor()
  await bea.locator("#message-2 summary").click()
  await bea.locator("#message-2 .message-actions").waitFor()
  assert.equal(await bea.locator("#message-2").getByText("Edit", {exact: true}).count(), 0)
  assert.equal(await bea.locator("#timeline").getAttribute("data-last"), "2")
  await change("PATCH", "/2", "Edited <script>bad()</script>")
  await bea.locator("#message-2").getByText("Edited <script>bad()</script>").waitFor()
  await change("DELETE", "/2", "")
  await bea.locator("#message-2").waitFor({state: "detached"})
  assert.equal(await bea.locator("#timeline").getAttribute("data-last"), "1")
  assert.equal(await bea.locator(".compose .editable").innerText(), "unsent draft")
  assert.equal(await bea.evaluate(() => window.originalMessage === document.querySelector("#message-1")), true)
  assert.deepEqual(loads, [])
  // Fill a page, then hold a message in view while the oldest row rolls off.
  for (let id = 3; id <= 42; id++) await change("POST", "", "Row " + id)
  await bea.locator("#message-42").waitFor()
  assert.equal(await bea.locator("#timeline article").count(), 40)
  const offset = await bea.evaluate(() => {
    const list = document.querySelector("#timeline")
    list.scrollTop = document.querySelector("#message-20").offsetTop - list.offsetTop
    return document.querySelector("#message-20").getBoundingClientRect().top
  })
  await change("POST", "", "Row 43")
  await bea.locator("#message-43").waitFor()
  assert.match(await bea.locator("#timeline .older").getAttribute("href"), /before=4$/)
  const current = await bea.locator("#message-20").evaluate(node => node.getBoundingClientRect().top)
  assert.ok(Math.abs(offset - current) < 2, "scroll jumped from " + offset + " to " + current)
  assert.deepEqual(loads, [])
  // Disconnect both transports while Bea is reading history. The old
  // viewport and the new tail will have no messages in common.
  // A second client on a network without WebSockets can still send via
  // HTTP while EventSource supplies live updates.
  const fallback = await ada.context().newPage()
  await fallback.addInitScript(() => { delete window.WebSocket })
  await fallback.goto(base + "/rooms/1")
  await fallback.waitForFunction(() => typeof offlineTimer === "undefined" && !running)
  await bea.bringToFront()
  await bea.context().setOffline(true)
  await bea.evaluate(() => {
    window.oldTitle = document.querySelector(".room-title")
    window.roomSocket.close()
  })
  await change("PATCH", "/20", "Edited while away")
  await change("DELETE", "/18", "")
  for (let id = 44; id <= 88; id++) await change("POST", "", "Row " + id)
  await bea.locator("#offline").waitFor()
  assert.equal(await bea.locator(".compose").evaluate(form => form.inert), true)
  assert.equal(await bea.locator(".compose").evaluate(form => {
    let canceled
    form.addEventListener("submit", event => { canceled = event.defaultPrevented }, {once: true, capture: true})
    form.requestSubmit()
    return canceled
  }), true)
  assert.equal(await fallback.locator(".compose").evaluate(form => form.inert), false)
  await fallback.close()
  await bea.context().setOffline(false)
  await bea.locator("#offline").waitFor({state: "hidden"})
  await bea.waitForFunction(() => window.readyCount > 2 && !running &&
    window.oldTitle !== document.querySelector(".room-title"))
  const resumed = await bea.evaluate(() => {
    const article = document.querySelector("#message-20")
    return [article?.getBoundingClientRect().top, article?.innerText]
  })
  assert.ok(Math.abs(current - resumed[0]) < 2, "lost reading position " + JSON.stringify(resumed))
  assert.match(resumed[1], /Edited while away/)
  assert.equal(await bea.locator("#message-18").count(), 0)
  assert.equal(await bea.locator(".compose .editable").innerText(), "unsent draft")
  await bea.evaluate(() => { window.oldTitle = document.querySelector(".room-title") })
  await change("POST", "", "Still reading")
  await bea.waitForFunction(() => !running && window.oldTitle !== document.querySelector(".room-title"))
  assert.equal(await bea.locator("#message-89").count(), 0)
  assert.ok(Math.abs(current - await bea.locator("#message-20").evaluate(node => node.getBoundingClientRect().top)) < 2)
  // Removing the first visible card during a disconnect must leave its
  // neighbor at the same viewport offset, even outside the latest page.
  const neighbor = await bea.evaluate(() => {
    const list = document.querySelector("#timeline")
    const top = list.getBoundingClientRect().top
    const card = [...list.querySelectorAll("article")].find(node => node.getBoundingClientRect().bottom > top)
    window.oldTitle = document.querySelector(".room-title")
    return {id: card.id.slice(8), next: card.nextElementSibling.id, y: card.nextElementSibling.getBoundingClientRect().top, count: window.readyCount}
  })
  await bea.context().setOffline(true)
  await bea.evaluate(() => window.roomSocket.close())
  await change("DELETE", "/" + neighbor.id, "")
  await bea.context().setOffline(false)
  await bea.waitForFunction(n => window.readyCount > n.count && !running &&
    window.oldTitle !== document.querySelector(".room-title"), neighbor)
  assert.equal(await bea.locator("#message-" + neighbor.id).count(), 0)
  assert.ok(Math.abs(neighbor.y - await bea.locator("#" + neighbor.next).evaluate(node => node.getBoundingClientRect().top)) < 2)
  assert.equal(await bea.locator(".compose").evaluate(form => form.inert), false)
  await bea.getByText("Latest messages", {exact: true}).click()
  await bea.locator("#message-89").waitFor()
  assert.deepEqual(await bea.locator("#timeline article").evaluateAll(rows => rows.map(row => row.id)),
    Array.from({length: 40}, (_, i) => "message-" + (50 + i)))
  assert.equal(await bea.locator(".compose .editable").innerText(), "unsent draft")
  await change("POST", "", "Live again")
  await bea.locator("#message-90").waitFor()
  // Headless Chrome keeps background pages visible. Advance only the
  // hidden timestamp, leaving WebSocket heartbeat timers on real time.
  async function hideFor(ms) {
    await bea.waitForFunction(() => !running)
    await bea.evaluate(ms => {
      window.oldTitle = document.querySelector(".room-title")
      Object.defineProperty(document, "hidden", {configurable: true, value: true})
      const now = Date.now
      const start = now() - ms
      Date.now = () => start
      try { document.dispatchEvent(new Event("visibilitychange")) }
      finally { Date.now = now }
    }, ms)
  }
  async function show() {
    return bea.evaluate(() => {
      delete document.hidden
      document.dispatchEvent(new Event("visibilitychange"))
      return running
    })
  }
  await hideFor(1000)
  assert.equal(await show(), false)
  await hideFor(61000)
  assert.equal(await show(), true)
  await bea.waitForFunction(() => !running && window.oldTitle !== document.querySelector(".room-title"))
  await hideFor(1000)
  await change("PATCH", "/90", "Updated while hidden")
  await bea.waitForFunction(() => pending && !running)
  assert.equal(await show(), true)
  await bea.locator("#message-90").getByText("Updated while hidden").waitFor()
  assert.equal(await bea.locator(".compose .editable").innerText(), "unsent draft")
  // Move Bea away from the first room, then let the background worker
  // deliver an unread notice and a second tab acknowledge it.
  await bea.goto(base + "/rooms/opens/new")
  // Freeze a real sidebar snapshot while newer notices arrive on the socket.
  await bea.addInitScript(() => {
    const fetch = window.fetch
    window.holdSidebar = () => {
      const resume = Promise.withResolvers()
      window.releaseSidebar = resume.resolve
      window.snapshot = undefined
      window.fetch = async (...args) => {
        const response = await fetch(...args)
        if (new URL(response.url).pathname === location.pathname) {
          window.fetch = fetch
          const html = await response.clone().text()
          const doc = new DOMParser().parseFromString(html, "text/html")
          window.snapshot = !!doc.querySelector('nav a[href="/rooms/1"]').querySelector(".unread")
          await resume.promise
        }
        return response
      }
    }
    window.holdSidebar()
  })
  const subscriptions = []
  bea.on("websocket", socket => socket.on("framereceived", ({payload}) => {
    const frame = JSON.parse(payload)
    if (frame.type === "confirm_subscription") subscriptions.push(JSON.parse(frame.identifier).channel)
  }))
  await bea.getByLabel("Room name").fill("Garden")
  await bea.getByText("Create room", {exact: true}).click()
  await bea.waitForFunction(() => window.signedRoom && window.readyCount === 1)
  await bea.waitForFunction(() => window.snapshot === false)
  for (const channel of ["ReadRoomsChannel", "UnreadRoomsChannel"]) {
    assert.ok(subscriptions.includes(channel) && subscriptions.indexOf(channel) < subscriptions.indexOf("RoomMessagesChannel"), subscriptions.join(", "))
  }
  await ada.bringToFront()
  await editor.fill("A notice for @Be")
  await ada.locator("#emoji-options [aria-selected=true]").waitFor()
  await editor.press("Tab")
  await ada.getByText("Send", {exact: true}).click()
  await bea.bringToFront()
  const badge = bea.locator('nav a[href="/rooms/1"] .unread')
  await bea.waitForFunction(() => JSON.parse(window.unreadFrame || "{}").message?.roomId === 1)
  await badge.waitFor()
  const alert = bea.locator('#room-alert a[href="/rooms/1"]')
  await alert.waitFor()
  assert.match(await alert.innerText(), /^New message in .+/)
  assert.deepEqual(Object.keys(await bea.evaluate(() => JSON.parse(window.unreadFrame).message)).sort(), ["alert", "at", "roomId"])
  await bea.evaluate(() => window.releaseSidebar())
  await bea.waitForFunction(() => !running)
  assert.equal(await badge.count(), 1)
  await bea.evaluate(() => window.holdSidebar())
  const refreshed = bea.evaluate(() => refresh())
  await bea.waitForFunction(() => window.snapshot === true)
  const second = await bea.context().newPage()
  await second.goto(base + "/rooms/1")
  await bea.waitForFunction(() => window.receipt?.room_id === 1)
  await badge.waitFor({state: "detached"})
  await alert.waitFor({state: "detached"})
  await bea.evaluate(() => window.releaseSidebar())
  await refreshed
  assert.equal(await badge.count(), 0)
  // Check all synthetic frames in one browser task. An authoritative
  // sidebar refresh between tasks can clear the synthetic unread badge.
  const counts = await bea.evaluate(() => {
    const count = () => document.querySelectorAll('nav a[href="/rooms/1"] .unread').length
    window.roomSocket.dispatchEvent(new MessageEvent("message", {data: window.unreadFrame}))
    const stale = count()
    const later = JSON.parse(window.unreadFrame)
    later.message.at = window.receipt.at
    window.roomSocket.dispatchEvent(new MessageEvent("message", {data: JSON.stringify(later)}))
    const tied = count()
    later.message.at += 0.001
    window.roomSocket.dispatchEvent(new MessageEvent("message", {data: JSON.stringify(later)}))
    return [stale, tied, count()]
  })
  assert.deepEqual(counts, [0, 0, 1])
  // Bea changes her preference in a separate tab. The active room must
  // refresh its sidebar without disturbing the composer or Ada's sidebar.
  await second.goto(base + "/rooms/1/involvement")
  await bea.bringToFront()
  await bea.waitForFunction(() => !running)
  await bea.locator(".compose .editable").fill("keep this draft")
  const link = 'nav a[href="/rooms/1"]'
  for (const value of ["invisible", "mentions"]) {
    await second.selectOption("select[name=involvement]", value)
    await Promise.all([
      second.waitForNavigation(),
      second.getByText("Save changes", {exact: true}).click()
    ])
    await bea.locator(link).waitFor({state: value === "invisible" ? "detached" : "visible"})
    assert.equal(await second.inputValue("select[name=involvement]"), value)
    assert.equal(await ada.locator(link).count(), 1)
    assert.equal(await bea.locator(".compose .editable").innerText(), "keep this draft")
  }
  // A valid session can receive a permanent disconnect. Navigating to
  // the room again would create a fresh socket behind the user's back.
  await bea.evaluate(() => { window.finalSocket = window.roomSocket })
  const attempts = []
  bea.on("websocket", socket => attempts.push(socket.url()))
  bea.on("request", request => {
    if (request.resourceType() === "eventsource") attempts.push(request.url())
  })
  await disconnect("/stop")
  await bea.waitForFunction(() => window.finalSocket?.readyState === WebSocket.CLOSED)
  await bea.evaluate(() => window.dispatchEvent(new Event("online")))
  await bea.locator("#offline").waitFor()
  assert.match(await bea.locator("#offline").innerText(), /Reload to reconnect/)
  assert.deepEqual(attempts, [])
  assert.equal(await bea.locator(".compose .editable").innerText(), "keep this draft")
  // The same remote command after revoking the session must evict the
  // room even from a hidden tab.
  const logout = await ada.context().newPage()
  await logout.goto(base + "/rooms/1")
  await logout.getByText("Sign out", {exact: true}).click()
  await ada.waitForURL(base + "/session/new")
  assert.deepEqual(errors, [])
} finally {
  await browser.close()
}
