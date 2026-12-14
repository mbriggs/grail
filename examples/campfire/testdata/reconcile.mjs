import assert from "node:assert/strict"
import {base, browser, errors, sharedRoom} from "./browser.mjs"

try {
  const {ada, bea} = await sharedRoom()
  await ada.waitForFunction(() => !running)
  const outbox = ada.locator("#outbox article")
  const editor = ada.locator(".compose .editable")
  const send = ada.getByText("Send", {exact: true})
  const endpoint = base + "/rooms/1/messages"
  const start = Promise.withResolvers()
  const finish = Promise.withResolvers()
  await ada.route(endpoint, async route => {
    await start.promise
    const response = await route.fetch()
    assert.equal(response.status(), 200)
    await finish.promise
    await route.fulfill({response})
  }, {times: 1})
  await editor.fill("Ada's message")
  await send.click()
  const client = await outbox.getAttribute("data-client-message-id")
  assert.ok(client)
  // A second member can supply the same correlation value. Only the
  // original sender's confirmed card may retire the local placeholder.
  await bea.evaluate(async id => {
    await fetch("/rooms/1/messages", {method: "POST", redirect: "manual",
      body: new URLSearchParams({
        authenticity_token: document.querySelector(".compose [name=authenticity_token]").value,
        "message[body]": "Bea's message", "message[client_message_id]": id
      })})
  }, client)
  await ada.locator("#message-1").waitFor()
  assert.equal(await ada.locator("#message-1").getAttribute("data-client-message-id"), client)
  assert.equal(await outbox.count(), 1)
  start.resolve()
  await ada.locator("#message-2").waitFor()
  await outbox.waitFor({state: "detached"})
  assert.deepEqual(await ada.locator("#timeline article .prose").allInnerTexts(), ["Bea's message", "Ada's message"])
  // Persisted edits target the database key, both with a shared client
  // value and with an unrelated one. Observe each edit in the other session.
  async function editBea(text) {
    await bea.evaluate(async text => {
      await fetch("/rooms/1/messages/1", {method: "POST", redirect: "manual",
        body: new URLSearchParams({_method: "PATCH", "message[body]": text,
          authenticity_token: document.querySelector(".compose [name=authenticity_token]").value})})
    }, text)
    await ada.locator("#message-1 .prose").filter({hasText: text}).waitFor()
    assert.equal(await ada.locator("#message-1 strong").innerText(), "Bea")
  }
  await editBea("First revision")
  assert.equal(await ada.locator("#message-2 strong").innerText(), "Ada")
  assert.equal(await ada.locator("#message-2 .prose").innerText(), "Ada's message")
  // Delete after broadcast but before the stale POST response arrives.
  await ada.evaluate(async () => {
    await fetch("/rooms/1/messages/2", {method: "POST", redirect: "manual",
      body: new URLSearchParams({_method: "DELETE",
        authenticity_token: document.querySelector(".compose [name=authenticity_token]").value})})
  })
  await ada.locator("#message-2").waitFor({state: "detached"})
  finish.resolve()

  // Force HTTP first on the next send. Starting it also waits for the
  // previous response handler to finish via the composer's send queue.
  await ada.evaluate(() => {
    window.held = []
    window.holdCard = 'id="message-3"'
  })
  const allowHTTP = Promise.withResolvers()
  await ada.route(endpoint, async route => {
    const response = await route.fetch()
    await allowHTTP.promise
    await route.fulfill({response})
  }, {times: 1})
  await editor.fill("HTTP first")
  await send.click()
  await ada.waitForFunction(() => window.held.length > 0)
  assert.equal(await ada.locator("#message-3").count(), 0)
  assert.equal(await outbox.count(), 1)
  allowHTTP.resolve()
  await ada.locator("#message-3").waitFor()
  await editBea("Second revision")
  assert.equal(await ada.locator("#message-3 .prose").innerText(), "HTTP first")
  await ada.evaluate(() => {
    window.holdCard = null
    for (const data of window.held) window.roomSocket.dispatchEvent(new MessageEvent("message", {data}))
  })
  assert.deepEqual(await ada.locator("#timeline article").evaluateAll(rows => rows.map(row => row.id)), ["message-1", "message-3"])
  assert.equal(await outbox.count(), 0)
  // Lose a broadcast and hold the HTTP acknowledgement beyond the queue's
  // grace period. A full room snapshot can still confirm the pending send.
  const delayed = Promise.withResolvers()
  await ada.evaluate(() => {
    window.held = []
    window.holdCard = 'id="message-4"'
  })
  await ada.route(endpoint, async route => {
    const response = await route.fetch()
    assert.equal(response.status(), 200)
    await delayed.promise
    await route.fulfill({response})
  }, {times: 1})
  const started = performance.now()
  await editor.fill("Unconfirmed")
  await send.click()
  await editor.fill("Following")
  await send.click()
  await ada.locator("#message-5").waitFor({timeout: 15000})
  assert.ok(performance.now() - started >= 9900)
  assert.equal(await ada.locator("#message-4").count(), 0)
  assert.deepEqual(await outbox.locator("p").allTextContents(), ["Unconfirmed"])
  await ada.evaluate(async () => {
    window.holdCard = null
    await refresh()
  })
  assert.equal(await outbox.count(), 0)
  assert.equal(await ada.locator("#message-4").count(), 1)
  const acknowledgement = ada.waitForResponse(response => response.url() === endpoint)
  delayed.resolve()
  await acknowledgement
  assert.deepEqual(errors, [])
} finally {
  await browser.close()
}
