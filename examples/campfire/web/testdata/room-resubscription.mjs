import assert from "node:assert/strict"
import {launch} from "../../testdata/browser.mjs"

const [url, reader] = process.argv.slice(2)
const browser = await launch()
try {
  const page = await browser.newPage()
  page.setDefaultTimeout(5000)
  await page.context().addCookies([{url, name:"session_token", value:reader}])
  // Only the Rails consumer should open a socket. Fetch the two actual
  // room pages for their signed names without starting Campfire's JS.
  const frames = []
  page.on("websocket", socket => socket.on("framereceived", ({payload}) => {
    const frame = JSON.parse(payload)
    if (frame.message) frames.push(frame.message)
  }))
  await page.goto(url + "/probe")
  await page.evaluate(async () => {
    const {createConsumer} = await import("/client.js")
    const names = {}
    for (const id of [1, 2]) {
      const html = await (await fetch("/rooms/" + id)).text()
      names[id] = new DOMParser().parseFromString(html, "text/html").querySelector("[data-stream]").dataset.stream
    }
    window.consumer = createConsumer("/cable")
    window.events = {1:[], 2:[]}
    window.subscribe = id => consumer.subscriptions.create({
      channel:"RoomMessagesChannel", signed_stream_name:names[id]
    }, {
      connected() { events[id].push("connected") },
      rejected() { events[id].push("rejected") },
      received() { events[id].push("received") },
      disconnected() { events[id].push("disconnected") }
    })
    subscribe(1)
    subscribe(2)
  })
  const step = async name => {
    const response = await page.request.post(url + "/" + name)
    assert.equal(response.status(), 200, await response.text())
  }
  const expect = async (id, ...want) => {
    await page.waitForFunction(([id, n]) => events[id].length >= n, [id, want.length])
    assert.deepEqual(await page.evaluate(id => events[id].splice(0), id), want)
  }
  await expect(1, "connected")
  await expect(2, "connected")
  await step("replace")
  await step("publish")
  await expect(1, "rejected")
  await expect(2, "received")

  // A new subscription sees the replacement membership. On reconnect,
  // Rails automatically resends both identifiers from the previous socket.
  await page.evaluate(() => { subscribe(1) })
  await expect(1, "connected")
  await page.evaluate(() => consumer.disconnect())
  await expect(1, "disconnected")
  await expect(2, "disconnected")
  await step("remove")
  await page.evaluate(() => consumer.connect())
  await expect(1, "rejected")
  await expect(2, "connected")
  await step("publish")
  await expect(2, "received")
  assert.equal(frames.length, 2)
  for (const frame of frames) assert.match(frame, /news for room 2/)
} finally {
  await browser.close()
}
