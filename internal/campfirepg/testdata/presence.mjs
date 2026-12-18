import assert from "node:assert/strict"
import {readFileSync} from "node:fs"
import {setTimeout as wait} from "node:timers/promises"
import {browser, errors, sharedRoom} from "./browser.mjs"

const probe = readFileSync(0, "utf8")
async function state(count, unread = false) {
  const expected = count + " " + unread
  const deadline = Date.now() + 3000
  for (;;) {
    const response = await fetch(probe)
    const actual = await response.text()
    assert.ok(response.ok, actual)
    if (actual === expected) return
    if (Date.now() >= deadline) assert.equal(actual, expected)
    await wait(20)
  }
}

try {
  const {ada, bea} = await sharedRoom()
  const now = new Date()
  await bea.clock.install({time: now})
  await bea.clock.pauseAt(new Date(+now + 10000))
  await bea.addInitScript(() => {
    window.presence = []
    const send = WebSocket.prototype.send
    WebSocket.prototype.send = function(data) {
      const {command, identifier} = JSON.parse(data)
      if (JSON.parse(identifier).channel === "PresenceChannel") window.presence.push(command)
      return send.call(this, data)
    }
    window.hide = hidden => {
      Object.defineProperty(document, "hidden", {value: hidden, configurable: true})
      document.dispatchEvent(new Event("visibilitychange"))
    }
    if (sessionStorage.hidden) window.hide(true)
  })
  await bea.reload()
  await bea.waitForFunction(() => window.readyCount === 1 && !running)
  await state(1)

  async function post(text) {
    await ada.locator(".compose .editable").fill(text)
    await ada.getByText("Send", {exact: true}).click()
    await ada.locator("#timeline .prose").getByText(text, {exact: true}).waitFor()
    await bea.waitForFunction(() => pending && !running)
  }
  async function reconnect(n) {
    await bea.evaluate(() => new Promise(resolve => {
      window.roomSocket.addEventListener("close", () => resolve())
      window.roomSocket.close()
    }))
    await bea.clock.runFor(2000)
    await bea.waitForFunction(n => window.readyCount === n, n)
    await bea.clock.runFor(6000)
  }

  // A deferred frame during a brief switch must not end presence early.
  await bea.evaluate(() => window.hide(true))
  await post("Brief switch")
  await bea.clock.runFor(4999)
  assert.deepEqual(await bea.evaluate(() => window.presence), ["subscribe"])
  await bea.evaluate(() => window.hide(false))
  await bea.locator("#message-1").waitFor()
  await bea.clock.runFor(5000)
  await state(1)
  assert.deepEqual(await bea.evaluate(() => window.presence), ["subscribe"])
  await reconnect(2)
  await state(1)

  await bea.evaluate(() => window.hide(true))
  await bea.clock.runFor(5000)
  await state(0)
  await post("While hidden")
  await state(0, true)
  await reconnect(3)
  await state(0, true)
  assert.deepEqual(await bea.evaluate(() => window.presence), ["subscribe", "subscribe", "unsubscribe"])
  await bea.evaluate(() => window.hide(false))
  await bea.locator("#message-2").waitFor()
  await bea.clock.runFor(4999)
  assert.equal(await bea.evaluate(() => window.presence.at(-1)), "unsubscribe")
  await bea.clock.runFor(1)
  await state(1)
  assert.equal(await bea.evaluate(() => window.presence.filter(c => c === "subscribe").length), 3)

  await bea.evaluate(() => { sessionStorage.hidden = "1" })
  await bea.reload()
  await bea.waitForFunction(() => window.readyCount === 1)
  await bea.clock.runFor(6000)
  await state(0)
  assert.deepEqual(await bea.evaluate(() => window.presence), [])
  assert.deepEqual(errors, [])
} finally {
  await browser.close()
}
