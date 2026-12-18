import assert from "node:assert/strict"
import {createRequire} from "node:module"

const {chromium} = createRequire(import.meta.url)(process.env.GRAIL_PLAYWRIGHT)
const browser = await chromium.launch({channel: process.env.GRAIL_BROWSER_CHANNEL || "chrome"})
try {
  async function replay(reader) {
    const page = await browser.newPage()
    const frames = []
    page.on("websocket", socket => socket.on("framereceived", ({payload}) => {
      const frame = JSON.parse(payload)
      if (frame.identifier) frames.push(frame.type || frame.message)
    }))
    await page.goto(process.argv[2])
    const result = await page.evaluate(async name => {
      document.cookie = "reader=" + name
      const {createConsumer} = await import("/client.js")
      const consumer = createConsumer("/cable")
      return new Promise(resolve => consumer.subscriptions.create("Posts", {
        received: resolve,
        rejected() { resolve("rejected") }
      }))
    }, reader)
    return {result, frames}
  }
  const [kept, removed] = await Promise.all([replay("kept"), replay("removed")])
  assert.deepEqual(kept, {result:"sunrise", frames:["confirm_subscription", "sunrise"]})
  assert.deepEqual(removed, {result:"rejected", frames:["confirm_subscription", "reject_subscription"]})
} finally {
  await browser.close()
}
