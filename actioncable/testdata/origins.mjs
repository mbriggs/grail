import assert from "node:assert/strict"
import {launchBrowser} from "../../internal/testcases/browser.mjs"

const [shop, other, socket] = process.argv.slice(2)
const browser = await launchBrowser()
try {
  const page = await browser.newPage()
  await page.goto(other)
  const denied = await page.evaluate(url => {
    document.cookie = "session=first"
    return new Promise(resolve => {
      const ws = new WebSocket(url, "actioncable-v1-json")
      ws.onopen = () => resolve(false)
      ws.onerror = () => resolve(true)
    })
  }, socket)
  assert.equal(denied, true)
  await page.goto(shop)
  const events = await page.evaluate(async url => {
    const {createConsumer} = await import("/client.js")
    const consumer = createConsumer(url)
    // Accelerate the upstream monitor without manually reopening a socket.
    consumer.connection.monitor.constructor.staleThreshold = 1
    const trace = []
    return new Promise((resolve, reject) => {
      const timer = setTimeout(() => reject(Error(JSON.stringify(trace))), 18000)
      consumer.subscriptions.create("Orders", {
        connected({reconnected}) {
          trace.push(["connected", reconnected])
          this.perform("identity")
        },
        received(id) {
          trace.push(id)
          document.cookie = "session=" + (id === "first" ? "second" : "revoked")
          this.perform("interrupt")
        },
        disconnected({willAttemptReconnect}) {
          trace.push(["retry", willAttemptReconnect])
          if (!willAttemptReconnect) {
            clearTimeout(timer)
            resolve(trace)
          }
        },
        rejected() { reject(Error("unexpected rejection")) }
      })
    })
  }, socket)
  assert.deepEqual(events, [
    ["connected", false], "first", ["retry", true],
    ["connected", true], "second", ["retry", true],
    ["retry", false]
  ])
} finally {
  await browser.close()
}
