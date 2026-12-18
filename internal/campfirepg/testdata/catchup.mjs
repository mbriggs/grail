import assert from "node:assert/strict"
import {base, browser, errors, sharedRoom} from "./browser.mjs"

try {
  const {ada, bea} = await sharedRoom()
  // Keep ordinary HTTP available while both live transports are down.
  const now = new Date()
  await bea.clock.install({time: now})
  await bea.clock.pauseAt(new Date(+now + 10000))
  await bea.route("**/rooms/1/events", route => route.abort())
  await bea.reload()
  await bea.waitForFunction(() => window.readyCount === 1 && !running)
  const texts = () => bea.locator("#timeline article .prose").allInnerTexts()
  async function post(page, text) {
    await page.locator(".compose .editable").fill(text)
    await page.getByText("Send", {exact: true}).click()
    await page.locator("#timeline").getByText(text, {exact: true}).waitFor()
  }
  await post(ada, "Already shown")
  await bea.locator("#message-1").waitFor()
  await bea.evaluate(() => new Promise(resolve => {
    window.seen = document.querySelector("#message-1")
    window.roomSocket.addEventListener("close", () => resolve())
    window.roomSocket.close()
  }))
  await post(ada, "Missed")
  await post(bea, "Sent")
  await post(bea, "Sent again")
  assert.deepEqual(await texts(), ["Already shown", "Sent", "Sent again"])

  // Let the next live broadcast overtake a real reconnect snapshot.
  const ready = Promise.withResolvers()
  const resume = Promise.withResolvers()
  await bea.route(base + "/rooms/1", async route => {
    const response = await route.fetch()
    ready.resolve(await response.text())
    await resume.promise
    await route.fulfill({response})
  }, {times: 1})
  await bea.evaluate(() => window.dispatchEvent(new Event("online")))
  await bea.waitForFunction(() => window.readyCount === 2 && running)
  const snapshot = await ready.promise
  assert.match(snapshot, /id="message-2"/)
  assert.doesNotMatch(snapshot, /id="message-5"/)
  await post(ada, "Live")
  await bea.waitForFunction(() => pending && running)
  resume.resolve()
  await bea.locator("#message-5").waitFor()
  await bea.waitForFunction(() => !running)
  assert.deepEqual(await texts(), ["Already shown", "Missed", "Sent", "Sent again", "Live"])
  assert.equal(await bea.evaluate(() => window.seen === document.querySelector("#message-1")), true)
  // Exhaust every pair of subsets of four ordered messages. For each
  // incoming message try the original and an edited body independently.
  const cases = await bea.evaluate(() => {
    const timeline = document.querySelector("#timeline")
    const doc = document.implementation.createHTMLDocument()
    const rows = [1, 2, 3, 4]
    let checked = 0
    for (let mask = 0; mask < 16; mask++) {
      for (let state = 0; state < 81; state++) {
        const old = new Map()
        timeline.replaceChildren()
        doc.body.innerHTML = '<section id="conversation" data-admin="false"><div class="room-title"></div><div id="timeline" data-unread="false" data-last="0"></div></section>'
        const next = doc.querySelector("#timeline")
        const want = []
        for (const id of rows) {
          const card = document.createElement("article")
          card.id = "message-" + id
          card.textContent = "original"
          if (mask & (1 << (id - 1))) {
            timeline.append(card)
            remember(card)
            old.set(card.id, card)
          }
          const mode = Math.floor(state / 3 ** (id - 1)) % 3
          if (!mode) continue
          const incoming = card.cloneNode(true)
          if (mode === 2) incoming.textContent = "edited"
          next.append(incoming)
          want.push([card.id, incoming.textContent, mode === 1 && old.has(card.id)])
        }
        refreshTimeline(timeline, doc)
        const got = Array.from(timeline.children, node => [node.id, node.textContent, node === old.get(node.id)])
        if (JSON.stringify(got) !== JSON.stringify(want)) return {mask, state, got, want}
        checked++
      }
    }
    return checked
  })
  assert.equal(cases, 1296)
  assert.deepEqual(errors, [])
} finally {
  await browser.close()
}
