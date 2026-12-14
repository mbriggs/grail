import assert from "node:assert/strict"
import {browser, errors, sharedRoom} from "./browser.mjs"

try {
  const {ada, bea} = await sharedRoom()
  // Freeze retries and the offline grace period, leaving both browsers'
  // network connections and the server on real time.
  const now = new Date()
  await bea.clock.install({time: now})
  await bea.clock.pauseAt(new Date(+now + 10000))
  await bea.reload()
  await bea.waitForFunction(() => window.readyCount === 1 && !running)
  await bea.locator(".compose .editable").fill("keep my draft")
  await bea.evaluate(() => {
    window.attempts = 0
    window.WebSocket = class extends WebSocket {
      constructor(...args) {
        super(...args)
        window.attempts++
      }
    }
  })
  // Finish the close handshake before cutting the network. Otherwise
  // Chrome can wait for the TCP timeout before delivering its close event.
  await bea.route("**/rooms/1/events", route => route.abort())
  await bea.evaluate(() => new Promise(resolve => {
    window.roomSocket.addEventListener("close", () => resolve())
    window.roomSocket.close()
  }))
  await bea.context().setOffline(true)
  // Repeat the disconnect while the first timer is still armed.
  await bea.clock.runFor(2000)
  await bea.waitForFunction(() => window.roomSocket.readyState === WebSocket.CLOSED)
  assert.equal(await bea.evaluate(() => window.attempts), 1)
  await ada.locator(".compose .editable").fill("Missed while away")
  await ada.getByText("Send", {exact: true}).click()
  await ada.locator("#message-1").waitFor()
  assert.equal(await bea.locator("#message-1").count(), 0)

  // Coming online should supersede the pending retry, even with timers
  // frozen. Repeated wakeups must never create a second active socket.
  await bea.context().setOffline(false)
  await bea.waitForFunction(() => window.readyCount === 2)
  await bea.evaluate(() => window.dispatchEvent(new Event("online")))
  await bea.locator("#message-1").getByText("Missed while away").waitFor()
  await bea.clock.runFor(6000)
  assert.equal(await bea.evaluate(() => window.attempts), 2)
  assert.equal(await bea.locator(".compose").evaluate(form => form.inert), false)
  assert.equal(await bea.locator(".compose .editable").innerText(), "keep my draft")

  // Leaving during backoff cancels both the scheduled and online retry.
  await bea.evaluate(() => new Promise(resolve => {
    window.roomSocket.addEventListener("close", () => {
      window.dispatchEvent(new PageTransitionEvent("pagehide"))
      window.dispatchEvent(new Event("online"))
      resolve()
    })
    window.roomSocket.close()
  }))
  await bea.clock.runFor(6000)
  assert.equal(await bea.evaluate(() => window.attempts), 2)
  assert.deepEqual(errors, [])
} finally {
  await browser.close()
}
