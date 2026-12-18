import assert from "node:assert/strict"
import {base, browser, errors, sharedRoom} from "./browser.mjs"

// Keep the real signed room name and cookie. Isolate the Rails client
// from Campfire's other subscriptions, HTTP reconciliation and SSE.
async function subscribe(room) {
  const token = await room.locator("#conversation").getAttribute("data-stream")
  const page = await room.context().newPage()
  await room.close()
  assert.ok(token)
  await page.route(base + "/client.js", route => route.fulfill({path: process.argv[3], contentType: "text/javascript"}))
  await page.goto(base + "/assets/messages.js")
  const frames = []
  page.on("pageerror", e => errors.push(e.message))
  page.on("websocket", socket => socket.on("framereceived", ({payload}) => frames.push(JSON.parse(payload))))
  await page.evaluate(async token => {
    const {createConsumer} = await import("/client.js")
    const consumer = createConsumer("/cable")
    const ready = Promise.withResolvers()
    const delivery = Promise.withResolvers()
    window.result = delivery.promise
    consumer.subscriptions.create({channel: "RoomMessagesChannel", signed_stream_name: token}, {
      received(html) {
        if (html === '<turbo-stream action="refresh"></turbo-stream>') ready.resolve()
        else delivery.resolve(html)
      },
      rejected() { delivery.resolve("rejected") }
    })
    await Promise.race([ready.promise, new Promise((_, reject) => setTimeout(() => reject(Error("no initial refresh")), 5000))])
  }, token)
  return {page, frames}
}

try {
  const {ada, bea} = await sharedRoom()
  const [kept, removed] = await Promise.all([subscribe(ada), subscribe(bea)])
  console.log("ready")
  const [article, result] = await Promise.all([kept, removed].map(({page}) => page.evaluate(() => window.result)))
  assert.match(article, /render barrier/)
  assert.equal(result, "rejected")
  assert.equal(kept.frames.filter(frame => typeof frame.message === "string" && frame.message.includes("render barrier")).length, 1)
  assert.deepEqual(removed.frames.filter(frame => !frame.type).map(frame => frame.message),
    ['<turbo-stream action="refresh"></turbo-stream>'])
  assert.equal(removed.frames.filter(frame => frame.type === "reject_subscription").length, 1)
  assert.deepEqual(errors, [])
} finally {
  await browser.close()
}
